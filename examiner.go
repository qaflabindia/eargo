package ear

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Examiner -- run a markdown-native evaluation suite against a runtime and grade
// every outcome, so quality is measured before prompts are optimized and
// regressions are caught before they ship.
//
// An evaluation is one markdown document in an evaluations directory: an
// ordinary intent document plus an `## Expected` section -- prose criteria for
// what should happen (a blocked refusal can itself be the expectation),
// `- field: value` bullets naming deliverable Data the decision must carry, and
// colon-less bullets as a graded rubric: each such criterion is judged
// separately, with its own verdict and rationale.
//
// Grading is a runtime judgment: with a model bound, JudgeDecisionQuality reads
// the expectation against the actual outcome and returns a verdict with a
// rationale -- once for the prose-and-fields expectation, once per rubric
// criterion. Offline, only the structural expectations (the field bullets) are
// checked -- by equality against the decision's delivered Data or normalized
// containment in the decision text -- and prose criteria are reported as
// **ungraded** rather than faked: a judgment nobody made is never written down.
//
// Every run is regression history: report.md is always the latest, each run is
// archived under a timestamp in reports/, and each report diffs itself against
// the previous one -- newly failing, newly passing, still failing.
//
// Compare answers the other question -- not "is this stack good?" but "which of
// these two is better?": both runtimes answer every evaluation, JudgePreference
// picks A, B or tie per expectation, and the report lands in comparison.md.
// Comparison refuses to run without a model.

const (
	reportFilename     = "report.md"
	reportsDirname     = "reports"
	comparisonFilename = "comparison.md"
	verdictSeparator   = " -- "
)

var knownVerdicts = map[string]bool{"passed": true, "failed": true, "ungraded": true}

// verdictString renders a tri-state grade: nil = ungraded, true = passed, false
// = FAILED. The exact casing is what the report heading carries and the prior
// report is read back with.
func verdictString(passed *bool) string {
	if passed == nil {
		return "ungraded"
	}
	if *passed {
		return "passed"
	}
	return "FAILED"
}

// CriterionResult is one rubric criterion's verdict: the authored criterion,
// whether the outcome satisfied it (nil when nobody could honestly judge), why.
type CriterionResult struct {
	Text      string
	Passed    *bool
	Rationale string
}

// Verdict is the criterion's grade word.
func (c CriterionResult) Verdict() string { return verdictString(c.Passed) }

// EvaluationResult is one graded evaluation: the verdict (nil when it could not
// be honestly graded), why, and the rubric's per-criterion verdicts.
type EvaluationResult struct {
	Name      string
	Passed    *bool
	Rationale string
	Expected  string
	Outcome   string
	Criteria  []CriterionResult
}

// Verdict is the evaluation's grade word.
func (r EvaluationResult) Verdict() string { return verdictString(r.Passed) }

// Examination is a whole suite's results, with the roll-up the CI gate reads and
// the regression diff against the previous report.
type Examination struct {
	RuntimeName string
	Results     []EvaluationResult
	// PriorVerdicts are the verdicts parsed from the previous report.md, or nil
	// when this is the first report -- a non-nil empty map means a previous
	// report existed but graded nothing, a different story than "no history".
	PriorVerdicts map[string]string
}

// Passed is true when nothing graded failed. Ungraded results do not fail the
// suite -- they are visible in the report instead.
func (e *Examination) Passed() bool {
	for _, result := range e.Results {
		if result.Passed != nil && !*result.Passed {
			return false
		}
	}
	return true
}

// Counts is the roll-up across evaluations and rubric criteria.
func (e *Examination) Counts() map[string]int {
	counts := map[string]int{"examined": len(e.Results)}
	for _, r := range e.Results {
		switch {
		case r.Passed == nil:
			counts["ungraded"]++
		case *r.Passed:
			counts["passed"]++
		default:
			counts["failed"]++
		}
		for _, c := range r.Criteria {
			counts["criteria"]++
			if c.Passed != nil && *c.Passed {
				counts["criteria_passed"]++
			}
			if c.Passed != nil && !*c.Passed {
				counts["criteria_failed"]++
			}
		}
	}
	return counts
}

// Changes is the regression diff against the previous report.
func (e *Examination) Changes() map[string][]string {
	prior := e.PriorVerdicts
	var newlyFailing, newlyPassing, stillFailing []string
	for _, result := range e.Results {
		verdict := result.Verdict()
		was := prior[result.Name]
		switch {
		case verdict == "FAILED" && was != "FAILED":
			newlyFailing = append(newlyFailing, result.Name)
		case verdict == "passed" && was == "FAILED":
			newlyPassing = append(newlyPassing, result.Name)
		case verdict == "FAILED" && was == "FAILED":
			stillFailing = append(stillFailing, result.Name)
		}
	}
	sortStrings(newlyFailing)
	sortStrings(newlyPassing)
	sortStrings(stillFailing)
	return map[string][]string{
		"newly failing": newlyFailing,
		"newly passing": newlyPassing,
		"still failing": stillFailing,
	}
}

// Render writes the whole examination as a reviewable markdown report.
func (e *Examination) Render() string {
	counts := e.Counts()
	headline := fmt.Sprintf("Examined: %d | Passed: %d | Failed: %d | Ungraded: %d",
		counts["examined"], counts["passed"], counts["failed"], counts["ungraded"])
	if counts["criteria"] > 0 {
		headline += fmt.Sprintf(" | Rubric criteria: %d/%d passed", counts["criteria_passed"], counts["criteria"])
	}
	lines := []string{"# Evaluation Report" + verdictSeparator + e.RuntimeName, "", headline}
	if e.PriorVerdicts != nil {
		lines = append(lines, "", "## Changes Since Last Report", "")
		changed := false
		for _, label := range []string{"newly failing", "newly passing", "still failing"} {
			if names := e.Changes()[label]; len(names) > 0 {
				lines = append(lines, "- "+label+": "+strings.Join(names, ", "))
				changed = true
			}
		}
		if !changed {
			lines = append(lines, "- no verdict changed since the last report")
		}
	}
	for _, result := range e.Results {
		lines = append(lines, "", "## "+result.Name+verdictSeparator+result.Verdict(), "")
		lines = append(lines, "Expected:", Quote(result.Expected), "")
		lines = append(lines, "Outcome:", Quote(result.Outcome), "")
		if result.Rationale != "" {
			lines = append(lines, "Why:", Quote(result.Rationale), "")
		}
		if len(result.Criteria) > 0 {
			lines = append(lines, "Rubric:")
			for _, c := range result.Criteria {
				line := "- " + c.Verdict() + ": " + c.Text
				if c.Rationale != "" {
					line += " (" + c.Rationale + ")"
				}
				lines = append(lines, line)
			}
			lines = append(lines, "")
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

// PreferenceResult is one pairwise verdict: which runtime's outcome better
// satisfied one evaluation's expectation, and why.
type PreferenceResult struct {
	Name       string
	Preference string // "A", "B" or "tie"
	Rationale  string
	Expected   string
	OutcomeA   string
	OutcomeB   string
}

// Comparison is a whole A/B run: every evaluation answered by both runtimes,
// with the pairwise preferences and the roll-up.
type Comparison struct {
	NameA   string
	NameB   string
	Results []PreferenceResult
}

// Counts tallies the preferences.
func (c *Comparison) Counts() map[string]int {
	counts := map[string]int{}
	for _, r := range c.Results {
		counts[r.Preference]++
	}
	return counts
}

// Render writes the comparison as a reviewable markdown report.
func (c *Comparison) Render() string {
	counts := c.Counts()
	lines := []string{
		fmt.Sprintf("# Comparison%sA: %s vs B: %s", verdictSeparator, c.NameA, c.NameB),
		"",
		fmt.Sprintf("Preferred A: %d | Preferred B: %d | Tie: %d", counts["A"], counts["B"], counts["tie"]),
	}
	for _, result := range c.Results {
		lines = append(lines, "", "## "+result.Name+verdictSeparator+result.Preference, "")
		lines = append(lines, "Expected:", Quote(result.Expected), "")
		lines = append(lines, fmt.Sprintf("Outcome A (%s):", c.NameA), Quote(result.OutcomeA), "")
		lines = append(lines, fmt.Sprintf("Outcome B (%s):", c.NameB), Quote(result.OutcomeB), "")
		if result.Rationale != "" {
			lines = append(lines, "Why:", Quote(result.Rationale), "")
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

// expectedField is one authored deliverable expectation, kept ordered so the
// rendered expectation is deterministic.
type expectedField struct {
	Name  string
	Value any
}

// Examiner examines a runtime against an evaluations directory, and compares two
// runtimes over the same directory.
type Examiner struct{}

// Examine grades every evaluation in directory, writes report.md, archives the
// run under reports/, and returns the examination (whose Passed is the CI gate).
func (e Examiner) Examine(rt *Runtime, directory string) (*Examination, error) {
	examination := &Examination{
		RuntimeName:   rt.Name,
		PriorVerdicts: priorVerdicts(filepath.Join(directory, reportFilename)),
	}
	paths, err := evaluationPaths(directory)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		result, err := e.examineOne(rt, path)
		if err != nil {
			return nil, err
		}
		examination.Results = append(examination.Results, result)
	}
	report := examination.Render()
	if err := os.WriteFile(filepath.Join(directory, reportFilename), []byte(report), 0o644); err != nil {
		return nil, err
	}
	if err := archiveReport(directory, report); err != nil {
		return nil, err
	}
	return examination, nil
}

// Compare has both runtimes answer every evaluation; JudgePreference prefers A,
// B or tie per expectation. judge is the model that judges -- pass one to keep
// the referee independent of the contestants; nil uses A's then B's model.
// Refuses without a model either way -- a preference judgment nobody made is
// never written down.
func (e Examiner) Compare(a, b *Runtime, directory string, judge LM) (*Comparison, error) {
	if judge == nil {
		if a.LM != nil {
			judge = a.LM
		} else if b.LM != nil {
			judge = b.LM
		}
	}
	if judge == nil {
		return nil, errors.New("compare needs a bound model on one of the runtimes -- a pairwise preference is " +
			"a judgment, and a judgment nobody made is never written down")
	}
	comparison := &Comparison{NameA: a.Name, NameB: b.Name}
	paths, err := evaluationPaths(directory)
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		text := string(data)
		prose, fields, criteria := expectation(text)
		expected := renderExpectation(prose, fields, criteria)
		outcomeA := e.outcomeOf(a, text)
		outcomeB := e.outcomeOf(b, text)
		preference, rationale := judgePreference(judge, expected, outcomeA, outcomeB)
		name := evaluationStem(path)
		comparison.Results = append(comparison.Results, PreferenceResult{
			Name: name, Preference: preference, Rationale: rationale,
			Expected: expected, OutcomeA: outcomeA, OutcomeB: outcomeB,
		})
		if a.ReasoningLog != nil {
			a.ReasoningLog.Record(Record{
				Stage:     "comparison",
				Inputs:    map[string]any{"evaluation": name, "expected": expected, "a": a.Name, "b": b.Name},
				Output:    preference,
				Rationale: rationale,
				Model:     "llm",
			})
		}
	}
	if err := os.WriteFile(filepath.Join(directory, comparisonFilename), []byte(comparison.Render()), 0o644); err != nil {
		return nil, err
	}
	return comparison, nil
}

// -- the suite's files -------------------------------------------------------

func evaluationPaths(directory string) ([]string, error) {
	glob, err := filepath.Glob(filepath.Join(directory, "*.md"))
	if err != nil {
		return nil, err
	}
	sortStrings(glob)
	var paths []string
	for _, path := range glob {
		base := filepath.Base(path)
		if base == reportFilename || base == comparisonFilename {
			continue
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// priorVerdicts reads the previous report's verdicts by evaluation name through
// the Section codec, or nil when there is no history.
func priorVerdicts(reportPath string) map[string]string {
	data, err := os.ReadFile(reportPath)
	if err != nil {
		return nil
	}
	verdicts := map[string]string{}
	for _, section := range ParseDocument(string(data)).Sections {
		name, verdict, found := lastCut(section.Name, verdictSeparator)
		if found && knownVerdicts[strings.ToLower(verdict)] {
			verdicts[name] = verdict
		}
	}
	return verdicts
}

// archiveReport appends this run to reports/ under a UTC timestamp.
func archiveReport(directory, report string) error {
	reports := filepath.Join(directory, reportsDirname)
	if err := os.MkdirAll(reports, 0o755); err != nil {
		return err
	}
	stamp := time.Now().UTC().Format("2006-01-02T15-04-05Z")
	path := filepath.Join(reports, stamp+".md")
	for counter := 2; ; counter++ {
		if _, err := os.Stat(path); err != nil {
			break
		}
		path = filepath.Join(reports, fmt.Sprintf("%s-%d.md", stamp, counter))
	}
	return os.WriteFile(path, []byte(report), 0o644)
}

// -- running one evaluation --------------------------------------------------

func (e Examiner) examineOne(rt *Runtime, path string) (EvaluationResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return EvaluationResult{}, err
	}
	text := string(data)
	prose, fields, criteria := expectation(text)
	outcome := e.outcomeOf(rt, text)

	passed, rationale, criterionResults := e.grade(rt, prose, fields, criteria, outcome)
	result := EvaluationResult{
		Name:      evaluationStem(path),
		Passed:    passed,
		Rationale: rationale,
		Expected:  renderExpectation(prose, fields, criteria),
		Outcome:   outcome,
		Criteria:  criterionResults,
	}
	if rt.ReasoningLog != nil {
		output := result.Verdict()
		if len(criterionResults) > 0 {
			parts := make([]string, 0, len(criterionResults))
			for _, c := range criterionResults {
				parts = append(parts, c.Verdict()+": "+c.Text)
			}
			output += "; rubric: " + strings.Join(parts, ", ")
		}
		model := ""
		if rt.LM != nil {
			model = "llm"
		}
		rt.ReasoningLog.Record(Record{
			Stage:     "evaluation",
			Inputs:    map[string]any{"evaluation": result.Name, "expected": result.Expected},
			Output:    output,
			Rationale: rationale,
			Model:     model,
		})
	}
	return result, nil
}

// outcomeOf is one runtime's answer to one evaluation, with its delivered Data
// appended -- the outcome every grading judgment reads. A governed refusal is an
// outcome an evaluation may well expect.
func (e Examiner) outcomeOf(rt *Runtime, text string) string {
	intent := IntentFromMarkdownSkipping(text, "expected")
	decision, err := rt.Reason(context.Background(), intent, nil)
	var outcome string
	var data map[string]any
	if err != nil {
		outcome = "BLOCKED: " + err.Error()
	} else {
		outcome = fmt.Sprint(decision)
		data = deliveredData(rt)
	}
	if len(data) == 0 {
		return outcome
	}
	parts := make([]string, 0, len(data))
	for name, value := range data {
		parts = append(parts, fmt.Sprintf("- %s: %v", name, value))
	}
	sortStrings(parts)
	return outcome + "\n\nData:\n" + strings.Join(parts, "\n")
}

// -- reading the expectation -------------------------------------------------

// expectation reads the `## Expected` section: prose, `field: value` bullets as
// deliverable expectations, and colon-less bullets as rubric criteria.
func expectation(text string) (string, []expectedField, []string) {
	var prose string
	var fields []expectedField
	var criteria []string
	for _, section := range ParseDocument(text).Sections {
		if !strings.Contains(Normalize(section.Name), "expected") {
			continue
		}
		body := section.StructuredBody()
		prose = body.Prose
		for _, bullet := range body.Bullets {
			name, value, ok := strings.Cut(bullet, ": ")
			if !ok {
				name, value, ok = strings.Cut(bullet, ":")
			}
			if ok && strings.TrimSpace(name) != "" {
				fields = append(fields, expectedField{Name: strings.TrimSpace(name), Value: Coerce(value)})
			} else if strings.TrimSpace(bullet) != "" {
				criteria = append(criteria, strings.TrimSpace(bullet))
			}
		}
	}
	return prose, fields, criteria
}

func renderExpectation(prose string, fields []expectedField, criteria []string) string {
	var parts []string
	if prose != "" {
		parts = append(parts, prose)
	}
	for _, f := range fields {
		parts = append(parts, fmt.Sprintf("- %s: %v", f.Name, f.Value))
	}
	for _, criterion := range criteria {
		parts = append(parts, "- "+criterion)
	}
	if len(parts) == 0 {
		return "no expectation declared"
	}
	return strings.Join(parts, "\n")
}

// -- grading -----------------------------------------------------------------

func (e Examiner) grade(rt *Runtime, prose string, fields []expectedField, criteria []string, outcome string) (*bool, string, []CriterionResult) {
	var passed *bool
	var rationale string
	var criterionResults []CriterionResult

	if rt.LM != nil {
		passed, rationale = e.gradeMainWithLLM(rt.LM, prose, fields, outcome)
		for _, criterion := range criteria {
			cp, cr := gradeWithLLM(rt.LM, criterion, outcome)
			criterionResults = append(criterionResults, CriterionResult{Text: criterion, Passed: cp, Rationale: cr})
		}
	} else {
		passed, rationale = e.gradeMainOffline(rt, prose, fields, outcome)
		for _, criterion := range criteria {
			criterionResults = append(criterionResults, CriterionResult{
				Text: criterion, Passed: nil,
				Rationale: "ungraded offline -- a rubric criterion needs a model to judge",
			})
		}
	}

	// A failed criterion fails the evaluation; all-passing criteria carry an
	// evaluation that had nothing else to grade.
	anyCriterionFailed := false
	allCriteriaPassed := len(criterionResults) > 0
	for _, c := range criterionResults {
		if c.Passed != nil && !*c.Passed {
			anyCriterionFailed = true
		}
		if c.Passed == nil || !*c.Passed {
			allCriteriaPassed = false
		}
	}
	if anyCriterionFailed {
		no := false
		passed = &no
	} else if passed == nil && allCriteriaPassed && prose == "" && len(fields) == 0 {
		yes := true
		passed = &yes
	}
	return passed, rationale, criterionResults
}

func (e Examiner) gradeMainWithLLM(lm LM, prose string, fields []expectedField, outcome string) (*bool, string) {
	if prose == "" && len(fields) == 0 {
		return nil, "no prose or field expectation declared; graded on the rubric alone"
	}
	return gradeWithLLM(lm, renderExpectation(prose, fields, nil), outcome)
}

func (e Examiner) gradeMainOffline(rt *Runtime, prose string, fields []expectedField, outcome string) (*bool, string) {
	if len(fields) > 0 {
		return gradeStructurally(fields, outcome, deliveredData(rt))
	}
	if prose != "" {
		return nil, "ungraded offline -- prose criteria need a model to judge; only field expectations are checked without one"
	}
	return nil, "ungraded -- the evaluation declares no expectation"
}

func gradeWithLLM(lm LM, expectation, outcome string) (*bool, string) {
	out, err := JudgeDecisionQuality.Run(context.Background(), lm, JudgeDecisionQualityIn{Expected: expectation, Actual: outcome})
	if err != nil {
		no := false
		return &no, "graded by the model failed: " + err.Error()
	}
	passed := out.Passed
	return &passed, out.Rationale
}

// gradeStructurally is the offline check: an expected field passes on equality
// against the decision's delivered Data, or -- when no Data carries it -- on
// normalized containment in the outcome text.
func gradeStructurally(fields []expectedField, outcome string, data map[string]any) (*bool, string) {
	delivered := map[string]any{}
	for name, value := range data {
		delivered[Normalize(name)] = value
	}
	var failures []string
	for _, f := range fields {
		key := Normalize(f.Name)
		if dv, ok := delivered[key]; ok {
			if !equal(dv, f.Value) {
				failures = append(failures, fmt.Sprintf("%s: delivered '%v', expected '%v'", f.Name, dv, f.Value))
			}
		} else if !strings.Contains(Normalize(outcome), Normalize(fmt.Sprint(f.Value))) {
			failures = append(failures, fmt.Sprintf("%s: '%v' not found in the outcome", f.Name, f.Value))
		}
	}
	if len(failures) > 0 {
		no := false
		return &no, "structural check only (no model bound): " + strings.Join(failures, "; ")
	}
	yes := true
	return &yes, "structural check only (no model bound): every expected field was honored"
}

func deliveredData(rt *Runtime) map[string]any {
	if rt.Memory == nil || len(rt.Memory.Working) == 0 {
		return nil
	}
	entry := rt.Memory.Working[len(rt.Memory.Working)-1]
	if entry.Evidence == nil {
		return nil
	}
	data, _ := entry.Evidence.Sources["data"].(map[string]any)
	return data
}

// -- pairwise preference -----------------------------------------------------

func judgePreference(lm LM, expected, outcomeA, outcomeB string) (string, string) {
	out, err := JudgePreference.Run(context.Background(), lm, PreferenceIn{Expected: expected, OutcomeA: outcomeA, OutcomeB: outcomeB})
	if err != nil {
		return "tie", "preference could not be judged: " + err.Error()
	}
	raw := Normalize(out.Preference)
	first := ""
	if fields := strings.Fields(raw); len(fields) > 0 {
		first = fields[0]
	}
	switch {
	case first == "a" || strings.HasPrefix(raw, "outcome a"):
		return "A", out.Rationale
	case first == "b" || strings.HasPrefix(raw, "outcome b"):
		return "B", out.Rationale
	case first == "tie" || first == "neither" || first == "both" || first == "equal" || first == "even":
		return "tie", out.Rationale
	}
	// An unreadable preference is a tie with the raw reply on the record --
	// never silently coerced to a winner.
	return "tie", fmt.Sprintf("unreadable preference '%s' treated as a tie -- %s", out.Preference, out.Rationale)
}

// -- helpers -----------------------------------------------------------------

func evaluationStem(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".md")
}

// lastCut splits s on the last occurrence of sep, returning (before, after, found).
func lastCut(s, sep string) (string, string, bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}
