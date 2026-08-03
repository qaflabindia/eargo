package ear

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Optimizer -- dev-time improvement of what the runtime reasons with, native to
// EAR and fed by the artifacts the runtime already produces: the reasoning trail
// and reviewer-labelled decision documents. No third-party optimizer, no dataset
// format to maintain.
//
// Three parts:
//
//  1. Read the trail as a corpus. TrainsetFromTrail turns the reasoning trail's
//     deliberation records (the JSONL machine codec) into Examples -- the exact
//     intent, context and stacked capabilities the model reasoned with, and the
//     decision it reached.
//  2. Read reviewer judgments as labels. VerdictsFromDocuments reads decision
//     documents a reviewer marked with a `## Review` section and a `Verdict:`.
//  3. Refine, natively. Refine reflectively improves a Judgment's instruction
//     against those examples, graded by the same JudgeDecisionQuality metric the
//     Examiner uses. RefineReasoner applies this to the Reasoner's core prompt --
//     and, because that signature is registered for refinement (refinement.go),
//     the improvement takes effect on the live pipeline.
//
// All dev-time, kept outside the per-cycle pipeline.
type Optimizer struct{}

// Example is one worked example drawn from the runtime's own record: what the
// model reasoned with and what it decided, plus an optional reviewer verdict.
// A plain record, not a framework object.
type Example struct {
	Intent       string
	Context      map[string]any
	Capabilities string
	Decision     string
	Verdict      *bool // nil = unreviewed, true = correct, false = incorrect
	Note         string
}

// SearchOutcome is what an instruction search found: the winning instruction,
// how it scored against the baseline on the held-out examples, and what the
// search spent finding it.
type SearchOutcome struct {
	Instruction     string
	BaselineScore   float64
	BestScore       float64
	Generations     int
	CandidatesTried int
	Evaluations     int
}

// The verdict vocabulary a reviewer's `Verdict:` line is read with. An
// unrecognized verdict is excluded rather than guessed at.
var (
	positiveVerdicts = map[string]bool{"correct": true, "pass": true, "passed": true, "yes": true, "true": true, "good": true, "approved": true}
	negativeVerdicts = map[string]bool{"incorrect": true, "fail": true, "failed": true, "no": true, "false": true, "wrong": true, "bad": true}
)

// -- read the trail ----------------------------------------------------------

// trailRecord is the subset of a JSONL trail record the optimizer reads.
type trailRecord struct {
	Stage  string         `json:"stage"`
	Inputs map[string]any `json:"inputs"`
	Output string         `json:"output"`
}

// TrainsetFromTrail turns a reasoning trail's deliberation records into
// Examples. It reads the JSONL machine codec (the ReasoningLog's Sink / a
// non-.md TrailFile) -- one JSON record per line; a line that is not a JSON
// record is skipped. A deliberation record with no decision is omitted.
func (Optimizer) TrainsetFromTrail(path string) ([]Example, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var examples []Example
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec trailRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.Stage != "deliberation" || strings.TrimSpace(rec.Output) == "" {
			continue
		}
		context, _ := rec.Inputs["context"].(map[string]any)
		examples = append(examples, Example{
			Intent:       str(rec.Inputs["intent"]),
			Context:      context,
			Capabilities: str(rec.Inputs["capabilities"]),
			Decision:     rec.Output,
		})
	}
	return examples, nil
}

// VerdictsFromDocuments reads reviewer-labelled decision documents: any `*.md`
// carrying a `## Review` section with a `Verdict:` line (and an optional
// blockquoted note). Documents with no review, or a verdict outside the
// vocabulary, are excluded -- never guessed.
func (Optimizer) VerdictsFromDocuments(directory string) ([]Example, error) {
	paths, err := filepath.Glob(filepath.Join(directory, "*.md"))
	if err != nil {
		return nil, err
	}
	sortStrings(paths)
	var labelled []Example
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var intent, decision, note string
		var verdict *bool
		for _, section := range ParseDocument(string(data)).Sections {
			key := Normalize(section.Name)
			blocks := labelledBlocks(section.Lines)
			switch {
			case key == "intent":
				intent = Unquote(section.Lines)
			case key == "decision":
				decision = Unquote(section.Lines)
			case strings.Contains(key, "review"):
				verdict = readVerdict(section.StructuredBody("verdict").Field("verdict"))
				if n := blocks["note"]; n != "" {
					note = n
				} else {
					note = Unquote(section.Lines)
				}
			}
		}
		if verdict == nil || decision == "" {
			continue
		}
		labelled = append(labelled, Example{Intent: intent, Decision: decision, Verdict: verdict, Note: note})
	}
	return labelled, nil
}

// -- the shared quality metric -----------------------------------------------

// Metric is a grader shared with the Examiner: with a model, a candidate
// decision is graded against the reference by JudgeDecisionQuality; without one,
// by normalized-containment equivalence -- structural, and only fit for smoke
// runs, which is exactly what no-model means.
func (Optimizer) Metric(lm LM) func(expected, actual string) float64 {
	return func(expected, actual string) float64 {
		if lm != nil {
			out, err := JudgeDecisionQuality.Run(context.Background(), lm, JudgeDecisionQualityIn{Expected: expected, Actual: actual})
			if err == nil && out.Passed {
				return 1.0
			}
			return 0.0
		}
		expectedKey, actualKey := Normalize(expected), Normalize(actual)
		if expectedKey != "" && (strings.Contains(actualKey, expectedKey) || strings.Contains(expectedKey, actualKey)) {
			return 1.0
		}
		return 0.0
	}
}

// -- native refinement -------------------------------------------------------

// Refine reflectively improves a Judgment's instruction against worked examples,
// in place. Requires a live model -- reflection is itself a judgment; with none
// bound this is a no-op returning the unchanged instruction. Returns the
// (possibly new) instruction.
func (Optimizer) Refine(judgment *Judgment, examples []Example, lm LM) (string, error) {
	if lm == nil {
		return judgment.Instruction, nil
	}
	if len(examples) == 0 {
		return "", errors.New("refine needs at least one example to reflect on")
	}
	out, err := RefineInstruction.Run(context.Background(), lm, RefineInstructionIn{
		CurrentInstruction: judgment.Instruction,
		Examples:           renderExamples(examples),
	})
	if err != nil {
		return "", err
	}
	if improved := strings.TrimSpace(out.ImprovedInstruction); improved != "" {
		judgment.Instruction = improved
	}
	return judgment.Instruction, nil
}

// RefineReasoner refines the Reasoner's core instruction (ReasonAboutIntent)
// against the trail -- and reviewer verdicts, when a reviews directory is given
// -- in one call, and commits the result so the live pipeline reasons with it.
// Returns the refined instruction.
func (o Optimizer) RefineReasoner(rt *Runtime, trailPath, reviewsDirectory string) (string, error) {
	examples, err := o.TrainsetFromTrail(trailPath)
	if err != nil {
		return "", err
	}
	if reviewsDirectory != "" {
		verdicts, err := o.VerdictsFromDocuments(reviewsDirectory)
		if err != nil {
			return "", err
		}
		examples = append(examples, verdicts...)
	}
	if len(examples) == 0 {
		return "", fmt.Errorf("no usable examples found in trail %q", trailPath)
	}
	base, ok := refinedJudgment("ReasonAboutIntent")
	if !ok {
		return "", errors.New("ReasonAboutIntent is not registered for refinement")
	}
	instruction, err := o.Refine(&base, examples, rt.LM)
	if err != nil {
		return "", err
	}
	setRefinement("ReasonAboutIntent", instruction, base.Demos)
	return instruction, nil
}

// RefineSkill reflectively improves a Skill's prompt against worked examples --
// the same reflection Refine uses for a Judgment's instruction, aimed at
// skill.Prompt instead. Requires a live model; with none bound it is a no-op
// returning the prompt unchanged.
func (Optimizer) RefineSkill(skill *Skill, examples []Example, lm LM) (string, error) {
	current := skill.Instruction()
	if lm == nil {
		return current, nil
	}
	if len(examples) == 0 {
		return "", errors.New("refine_skill needs at least one example to reflect on")
	}
	out, err := RefineInstruction.Run(context.Background(), lm, RefineInstructionIn{
		CurrentInstruction: current,
		Examples:           renderExamples(examples),
	})
	if err != nil {
		return "", err
	}
	if improved := strings.TrimSpace(out.ImprovedInstruction); improved != "" {
		skill.Prompt = improved
	}
	return skill.Instruction(), nil
}

// PersistSkill writes a refined Skill back into its stacked skills.md, replacing
// just that skill's section -- the round-trip Skill.ToMarkdown was built for, so
// a refined skill is reviewable and diffable exactly like a human-authored one.
// Every other section is carried forward untouched.
func (Optimizer) PersistSkill(path string, skill *Skill) (string, error) {
	key := Normalize(skill.Name)
	rendered := strings.TrimRight(skill.ToMarkdown(), "\n")
	var parts []string
	replaced := false
	if data, err := os.ReadFile(path); err == nil {
		document := ParseDocument(string(data))
		if document.Title != "" {
			parts = append(parts, "# "+document.Title)
		}
		for _, section := range document.Sections {
			if Normalize(section.Name) == key {
				parts = append(parts, rendered)
				replaced = true
			} else {
				parts = append(parts, "## "+section.Name+"\n"+strings.TrimSpace(strings.Join(section.Lines, "\n")))
			}
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if !replaced {
		parts = append(parts, rendered)
	}
	var clean []string
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(strings.Join(clean, "\n\n")+"\n"), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// -- iterative instruction search --------------------------------------------

// SearchOptions configures Search. Zero values default to 2 generations, 2
// candidates, a 0.5 holdout split, and the shared quality metric.
type SearchOptions struct {
	Generations int
	Candidates  int
	Holdout     float64
	Metric      func(expected, actual string) float64
}

// Search iteratively improves a Judgment's instruction: each generation the
// model proposes candidate rewrites (reflecting on the current best and the
// failures), each candidate is graded on held-out reference examples by the
// shared quality metric, and the best survives. The loop, the split and the
// selection are code; the proposals and the grading are the model. Requires a
// live model -- optimization is judgment, so offline it refuses. A search that
// finds nothing better than the baseline changes nothing.
func (o Optimizer) Search(judgment *Judgment, examples []Example, lm LM, opts SearchOptions) (SearchOutcome, error) {
	if lm == nil {
		return SearchOutcome{}, errors.New("search needs a live model -- optimization is judgment, and nobody made one offline")
	}
	if opts.Generations <= 0 {
		opts.Generations = 2
	}
	if opts.Candidates <= 0 {
		opts.Candidates = 2
	}
	if opts.Holdout <= 0 {
		opts.Holdout = 0.5
	}
	var references, failures []Example
	for _, e := range examples {
		if e.Decision != "" && !(e.Verdict != nil && !*e.Verdict) {
			references = append(references, e)
		}
		if e.Verdict != nil && !*e.Verdict {
			failures = append(failures, e)
		}
	}
	if len(references) == 0 {
		return SearchOutcome{}, errors.New("search needs at least one reference example (a decision not judged incorrect)")
	}
	cut := max(1, int(float64(len(references))*opts.Holdout))
	if cut > len(references) {
		cut = len(references)
	}
	heldOut := references[:cut]
	reflectOn := append(append([]Example{}, references[cut:]...), failures...)
	if len(reflectOn) == 0 {
		reflectOn = references
	}

	grade := opts.Metric
	if grade == nil {
		grade = o.Metric(lm)
	}
	if len(judgment.Outputs) == 0 {
		return SearchOutcome{}, errors.New("search needs a judgment with at least one output")
	}
	primary := judgment.Outputs[0]
	evaluations := 0

	score := func(instruction string) float64 {
		original := judgment.Instruction
		judgment.Instruction = instruction
		defer func() { judgment.Instruction = original }()
		total := 0.0
		for _, e := range heldOut {
			values := map[string]any{}
			for _, spec := range judgment.Inputs {
				if v := exampleField(e, spec.Name); valueString(v) != "" {
					values[spec.Name] = v
				}
			}
			pred, err := judgment.Run(context.Background(), lm, values)
			if err != nil {
				continue
			}
			reference := valueString(exampleField(e, primary.Name))
			if reference == "" {
				reference = e.Decision
			}
			total += grade(reference, pred.Text(primary.Name))
			evaluations++
		}
		if len(heldOut) == 0 {
			return 0
		}
		return total / float64(len(heldOut))
	}

	baseline := judgment.Instruction
	best, bestScore := baseline, score(baseline)
	baselineScore := bestScore
	tried := 0

	for g := 0; g < opts.Generations; g++ {
		var proposedThisGeneration []string
		for c := 0; c < opts.Candidates; c++ {
			rendered := renderExamples(reflectOn)
			if len(proposedThisGeneration) > 0 {
				clipped := make([]string, len(proposedThisGeneration))
				for i, p := range proposedThisGeneration {
					clipped[i] = firstChars(p, 300)
				}
				rendered += "\n\nAlready proposed this round (propose something meaningfully different):\n" + strings.Join(clipped, "\n---\n")
			}
			out, err := RefineInstruction.Run(context.Background(), lm, RefineInstructionIn{CurrentInstruction: best, Examples: rendered})
			if err != nil {
				continue
			}
			proposal := strings.TrimSpace(out.ImprovedInstruction)
			if proposal == "" || proposal == best {
				continue
			}
			proposedThisGeneration = append(proposedThisGeneration, proposal)
			tried++
			if candidateScore := score(proposal); candidateScore > bestScore {
				best, bestScore = proposal, candidateScore
			}
		}
	}

	// The winner is applied only if it did not lose to the baseline.
	if bestScore >= baselineScore {
		judgment.Instruction = best
	} else {
		judgment.Instruction = baseline
	}
	return SearchOutcome{
		Instruction:     judgment.Instruction,
		BaselineScore:   baselineScore,
		BestScore:       max(bestScore, baselineScore),
		Generations:     opts.Generations,
		CandidatesTried: tried,
		Evaluations:     evaluations,
	}, nil
}

// -- worked-example demos ----------------------------------------------------

// SelectDemos chooses which worked examples earn a place in the judgment's
// prompt: reviewer-approved first, then unreviewed, never ones judged incorrect,
// within a character budget enforced in code. Sets judgment.Demos and returns
// them.
func (Optimizer) SelectDemos(judgment *Judgment, examples []Example, budgetChars int) []map[string]any {
	if budgetChars <= 0 {
		budgetChars = 4000
	}
	var ranked []Example
	for _, e := range examples {
		if e.Verdict != nil && *e.Verdict {
			ranked = append(ranked, e)
		}
	}
	for _, e := range examples {
		if e.Verdict == nil {
			ranked = append(ranked, e)
		}
	}
	fields := allFields(*judgment)
	outputs := map[string]bool{}
	for _, spec := range judgment.Outputs {
		outputs[spec.Name] = true
	}
	var demos []map[string]any
	spent := 0
	for _, e := range ranked {
		demo := map[string]any{}
		for _, spec := range fields {
			if v := exampleField(e, spec.Name); valueString(v) != "" {
				demo[spec.Name] = v
			}
		}
		hasOutput := false
		for name := range demo {
			if outputs[name] {
				hasOutput = true
				break
			}
		}
		if !hasOutput {
			continue // a worked example without its answer teaches nothing
		}
		size := 0
		for _, v := range demo {
			size += len(valueString(v))
		}
		if spent+size > budgetChars {
			break
		}
		demos = append(demos, demo)
		spent += size
	}
	judgment.Demos = demos
	return demos
}

// -- persisted instructions --------------------------------------------------

// SaveInstructions writes every refineable signature's instruction (and demos)
// to a reviewable markdown file -- a persisted, diffable override of the shipped
// defaults in signatures.go.
func (Optimizer) SaveInstructions(path string) (string, error) {
	lines := []string{"# Instructions -- refined", ""}
	for _, name := range refinableNames() {
		judgment, ok := refinedJudgment(name)
		if !ok {
			continue
		}
		lines = append(lines, "## "+name, "", "Instruction:", Quote(judgment.Instruction), "")
		for number, demo := range judgment.Demos {
			lines = append(lines, fmt.Sprintf("### %s demo %d", name, number+1), "")
			for _, spec := range allFields(judgment) {
				if v, ok := demo[spec.Name]; ok {
					lines = append(lines, capitalizeFirst(spec.Name)+":", Quote(valueString(v)), "")
				}
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// LoadInstructions applies a persisted instructions file back onto the
// refineable signatures. Refined instructions apply process-wide -- the same
// scope as editing signatures.go, which is what this file is: a reviewable
// override of it. Returns the names applied.
func (Optimizer) LoadInstructions(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	byKey := map[string]string{}
	for _, name := range refinableNames() {
		byKey[Normalize(name)] = name
	}
	var applied []string
	var currentName string
	var currentDemos []map[string]any
	for _, section := range ParseDocument(string(data)).Sections {
		key := Normalize(section.Name)
		blocks := labelledBlocks(section.Lines)
		if name, ok := byKey[key]; ok {
			currentName, currentDemos = name, nil
			if instruction := blocks["instruction"]; instruction != "" {
				setRefinement(name, instruction, nil)
				applied = append(applied, name)
			}
		} else if strings.Contains(key, "demo") && currentName != "" {
			base, _ := refinedJudgment(currentName)
			demo := map[string]any{}
			for _, spec := range allFields(base) {
				if v := blocks[Normalize(spec.Name)]; v != "" {
					demo[spec.Name] = v
				}
			}
			if len(demo) > 0 {
				currentDemos = append(currentDemos, demo)
				setRefinement(currentName, "", currentDemos)
			}
		}
	}
	return applied, nil
}

// -- helpers -----------------------------------------------------------------

func renderExamples(examples []Example) string {
	rendered := make([]string, 0, len(examples))
	for _, e := range examples {
		rendered = append(rendered, renderExample(e))
	}
	return strings.Join(rendered, "\n\n")
}

func renderExample(e Example) string {
	lines := []string{"Intent: " + e.Intent, "Decision: " + e.Decision}
	if e.Verdict != nil {
		verdict := "incorrect"
		if *e.Verdict {
			verdict = "correct"
		}
		lines = append(lines, "Reviewer verdict: "+verdict)
	}
	if e.Note != "" {
		lines = append(lines, "Reviewer note: "+e.Note)
	}
	return strings.Join(lines, "\n")
}

// exampleField maps a Judgment field's ear-name onto the Example's value.
func exampleField(e Example, name string) any {
	switch Normalize(name) {
	case "intent":
		return e.Intent
	case "context":
		return e.Context
	case "capabilities":
		return e.Capabilities
	case "decision":
		return e.Decision
	case "note":
		return e.Note
	}
	return ""
}

func valueString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case map[string]any:
		if len(t) == 0 {
			return ""
		}
		return fmt.Sprint(t)
	}
	return fmt.Sprint(v)
}

func readVerdict(value string) *bool {
	words := strings.Fields(Normalize(value))
	if len(words) == 0 {
		return nil
	}
	if positiveVerdicts[words[0]] {
		t := true
		return &t
	}
	if negativeVerdicts[words[0]] {
		f := false
		return &f
	}
	return nil
}

func allFields(j Judgment) []Field {
	return append(append([]Field{}, j.Inputs...), j.Outputs...)
}

func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func str(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
