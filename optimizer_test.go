package ear

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// restoreRefinements snapshots the process-global refinement registry and
// restores it after the test, so registry-mutating tests never leak into others.
func restoreRefinements(t *testing.T) {
	t.Helper()
	snapshot := map[string]Judgment{}
	for _, name := range refinableNames() {
		if j, ok := refinedJudgment(name); ok {
			snapshot[name] = j
		}
	}
	t.Cleanup(func() {
		for name, j := range snapshot {
			setRefinement(name, j.Instruction, j.Demos)
		}
	})
}

// -- reading the corpus ------------------------------------------------------

func TestTrainsetFromTrail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trail.jsonl")
	lines := strings.Join([]string{
		`{"stage":"deliberation","inputs":{"intent":"Underwrite a loan","context":{"amount":20000},"capabilities":"Analyst persona"},"output":"Approved the loan"}`,
		`{"stage":"policy","inputs":{},"output":"complies"}`,
		`{"stage":"deliberation","inputs":{"intent":"Wire funds"},"output":""}`,
		`not json at all`,
	}, "\n")
	if err := os.WriteFile(path, []byte(lines+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	examples, err := (Optimizer{}).TrainsetFromTrail(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(examples) != 1 {
		t.Fatalf("only the completed deliberation record should become an example, got %d", len(examples))
	}
	e := examples[0]
	if e.Intent != "Underwrite a loan" || e.Decision != "Approved the loan" || e.Capabilities != "Analyst persona" {
		t.Errorf("example not read faithfully: %+v", e)
	}
}

func TestVerdictsFromDocuments(t *testing.T) {
	dir := t.TempDir()
	good := "# Decision\n\n## Intent\n\n> Underwrite a loan\n\n## Decision\n\n> Approved the loan\n\n## Review\n\nVerdict: correct\n\nNote:\n> looks right\n"
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	noReview := "# Decision\n\n## Decision\n\n> Something\n"
	if err := os.WriteFile(filepath.Join(dir, "b.md"), []byte(noReview), 0o644); err != nil {
		t.Fatal(err)
	}
	unknown := "# Decision\n\n## Decision\n\n> Whatever\n\n## Review\n\nVerdict: maybe\n"
	if err := os.WriteFile(filepath.Join(dir, "c.md"), []byte(unknown), 0o644); err != nil {
		t.Fatal(err)
	}
	examples, err := (Optimizer{}).VerdictsFromDocuments(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(examples) != 1 {
		t.Fatalf("only the reviewed, in-vocabulary document should yield an example, got %d", len(examples))
	}
	e := examples[0]
	if e.Verdict == nil || !*e.Verdict || e.Decision != "Approved the loan" || !strings.Contains(e.Note, "looks right") {
		t.Errorf("verdict not read faithfully: %+v", e)
	}
}

// -- the shared metric -------------------------------------------------------

func TestMetricOfflineContainment(t *testing.T) {
	grade := (Optimizer{}).Metric(nil)
	if grade("approved", "the loan was approved") != 1.0 {
		t.Error("containment should score a matching decision 1.0")
	}
	if grade("approved", "the loan was declined") != 0.0 {
		t.Error("a non-matching decision should score 0.0")
	}
}

// -- native refinement -------------------------------------------------------

func TestRefineIsANoOpOffline(t *testing.T) {
	j := &Judgment{Instruction: "original"}
	out, err := (Optimizer{}).Refine(j, []Example{{Intent: "i", Decision: "d"}}, nil)
	if err != nil || out != "original" || j.Instruction != "original" {
		t.Errorf("offline refine must be a no-op, got %q err=%v", out, err)
	}
}

func TestRefineImprovesWithAModel(t *testing.T) {
	lm := &ScriptedLM{Replies: []string{Reply("improved_instruction", "BETTER: judge more carefully")}}
	j := &Judgment{Instruction: "original", Inputs: []Field{{Name: "intent"}}, Outputs: []Field{{Name: "decision"}}}
	out, err := (Optimizer{}).Refine(j, []Example{{Intent: "i", Decision: "d"}}, lm)
	if err != nil {
		t.Fatal(err)
	}
	if out != "BETTER: judge more carefully" || j.Instruction != out {
		t.Errorf("refine should rewrite the instruction in place, got %q", out)
	}
}

func TestRefineNeedsExamplesWithAModel(t *testing.T) {
	lm := &ScriptedLM{}
	if _, err := (Optimizer{}).Refine(&Judgment{Instruction: "x"}, nil, lm); err == nil {
		t.Error("refine with a model but no examples should error")
	}
}

func TestRefineReasonerTakesEffectOnTheLivePipeline(t *testing.T) {
	restoreRefinements(t)

	trail := filepath.Join(t.TempDir(), "trail.jsonl")
	if err := os.WriteFile(trail, []byte(
		`{"stage":"deliberation","inputs":{"intent":"Underwrite a loan"},"output":"Approved"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lm := &ScriptedLM{Replies: []string{Reply("improved_instruction", "REASON BETTER: weigh the risk grade first")}}
	rt := NewRuntime("R")
	rt.LM = lm

	instruction, err := (Optimizer{}).RefineReasoner(rt, trail, "")
	if err != nil {
		t.Fatal(err)
	}
	if instruction != "REASON BETTER: weigh the risk grade first" {
		t.Errorf("refined instruction = %q", instruction)
	}
	// The live typed Signature now renders with the refined instruction --
	// proof the registry bridge reaches the pipeline.
	if rendered := ReasonAboutIntent.Render(ReasonIn{Intent: "x"}); !strings.Contains(rendered, "REASON BETTER") {
		t.Errorf("the live ReasonAboutIntent should use the refined instruction, prompt:\n%s", rendered)
	}
}

func TestRefineSkillImprovesThePrompt(t *testing.T) {
	lm := &ScriptedLM{Replies: []string{Reply("improved_instruction", "SHARPER: grade strictly")}}
	skill := &Skill{Name: "risk_grade", Prompt: "grade the risk"}
	out, err := (Optimizer{}).RefineSkill(skill, []Example{{Intent: "i", Decision: "d"}}, lm)
	if err != nil {
		t.Fatal(err)
	}
	if skill.Prompt != "SHARPER: grade strictly" || out != skill.Instruction() {
		t.Errorf("refine_skill should rewrite the prompt, got prompt=%q", skill.Prompt)
	}
}

func TestPersistSkillReplacesJustItsSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skills.md")
	original := "# Skills\n\n## risk_grade\n\nDescription: grades risk\n\nold prompt\n\n## other_skill\n\nkeep me untouched\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	skill := &Skill{Name: "risk_grade", Description: "grades risk", Prompt: "NEW REFINED PROMPT"}
	if _, err := (Optimizer{}).PersistSkill(path, skill); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	if !strings.Contains(text, "NEW REFINED PROMPT") || strings.Contains(text, "old prompt") {
		t.Errorf("the refined skill should replace its own section:\n%s", text)
	}
	if !strings.Contains(text, "## other_skill") || !strings.Contains(text, "keep me untouched") {
		t.Errorf("other sections must be carried forward:\n%s", text)
	}
}

// -- iterative search --------------------------------------------------------

// conditionalLM answers based on the prompt: it proposes a refined instruction
// for a RefineInstruction call, and (for the judgment under search) answers
// "GOOD" once the refined instruction is in play, "BAD" before -- so a search
// can measurably improve.
type conditionalLM struct{ history []Call }

func (c *conditionalLM) Complete(_ context.Context, prompt, system, cachePrefix string) (string, error) {
	c.history = append(c.history, Call{Prompt: prompt})
	if strings.Contains(prompt, "Improve a reasoning instruction") {
		return Reply("improved_instruction", "REFINED: always decide GOOD"), nil
	}
	if strings.Contains(prompt, "REFINED") {
		return Reply("decision", "GOOD"), nil
	}
	return Reply("decision", "BAD"), nil
}
func (c *conditionalLM) Calls() []Call { return c.history }

func TestSearchImprovesAndAppliesTheWinner(t *testing.T) {
	lm := &conditionalLM{}
	j := &Judgment{
		Instruction: "baseline instruction",
		Inputs:      []Field{{Name: "intent"}},
		Outputs:     []Field{{Name: "decision"}},
	}
	examples := []Example{{Intent: "underwrite", Decision: "GOOD"}}
	grade := func(expected, actual string) float64 {
		if strings.Contains(actual, "GOOD") {
			return 1.0
		}
		return 0.0
	}
	outcome, err := (Optimizer{}).Search(j, examples, lm, SearchOptions{Generations: 1, Candidates: 1, Holdout: 1.0, Metric: grade})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outcome.Instruction, "REFINED") || j.Instruction != outcome.Instruction {
		t.Errorf("a better instruction should win and be applied, got %q", outcome.Instruction)
	}
	if outcome.BestScore <= outcome.BaselineScore {
		t.Errorf("the winner should beat the baseline: baseline=%v best=%v", outcome.BaselineScore, outcome.BestScore)
	}
	if outcome.CandidatesTried == 0 {
		t.Error("the search should have tried at least one candidate")
	}
}

func TestSearchRefusesOffline(t *testing.T) {
	if _, err := (Optimizer{}).Search(&Judgment{}, nil, nil, SearchOptions{}); err == nil {
		t.Error("search offline should refuse -- optimization is judgment")
	}
}

// -- demos -------------------------------------------------------------------

func TestSelectDemosRanksApprovedFirstAndSkipsIncorrect(t *testing.T) {
	j := &Judgment{Inputs: []Field{{Name: "intent"}}, Outputs: []Field{{Name: "decision"}}}
	yes, no := true, false
	examples := []Example{
		{Intent: "approved-one", Decision: "da", Verdict: &yes},
		{Intent: "unreviewed", Decision: "db"},
		{Intent: "wrong", Decision: "dc", Verdict: &no},
		{Intent: "no-answer"}, // no decision -> teaches nothing
	}
	demos := (Optimizer{}).SelectDemos(j, examples, 4000)
	if len(demos) != 2 {
		t.Fatalf("approved + unreviewed should be selected, not incorrect or answerless, got %d", len(demos))
	}
	if demos[0]["decision"] != "da" {
		t.Errorf("the approved example should rank first, got %+v", demos[0])
	}
	if len(j.Demos) != 2 {
		t.Error("SelectDemos should set the judgment's demos")
	}
}

// -- persisted instructions --------------------------------------------------

func TestSaveAndLoadInstructionsRoundTrip(t *testing.T) {
	restoreRefinements(t)
	setRefinement("ReasonAboutIntent", "CUSTOM REFINED INSTRUCTION", nil)

	path := filepath.Join(t.TempDir(), "instructions.md")
	if _, err := (Optimizer{}).SaveInstructions(path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "## ReasonAboutIntent") || !strings.Contains(string(data), "CUSTOM REFINED INSTRUCTION") {
		t.Fatalf("saved file should carry the refined instruction:\n%s", data)
	}

	// Overwrite the live refinement, then load it back from disk.
	setRefinement("ReasonAboutIntent", "SOMETHING ELSE ENTIRELY", nil)
	applied, err := (Optimizer{}).LoadInstructions(path)
	if err != nil {
		t.Fatal(err)
	}
	if !containsString(applied, "ReasonAboutIntent") {
		t.Errorf("load should report ReasonAboutIntent applied, got %v", applied)
	}
	got, _ := refinedJudgment("ReasonAboutIntent")
	if got.Instruction != "CUSTOM REFINED INSTRUCTION" {
		t.Errorf("load should restore the persisted instruction, got %q", got.Instruction)
	}
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
