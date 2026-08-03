package ear

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ptrBool(b bool) *bool { return &b }

func writeEval(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A valid, policy-compliant intent for buildRuntime, plus an Expected section.
func evalDoc(expected string) string {
	return "# Underwrite a loan\n\n## Context\n\n- loan_amount: 20000\n- debt_to_income: 0.28\n\n## Expected\n\n" + expected + "\n"
}

// -- reading the expectation -------------------------------------------------

func TestExpectationParsesFieldsAndCriteria(t *testing.T) {
	prose, fields, criteria := expectation(
		"# X\n\n## Expected\n\nThe decision should be conservative.\n\n- grade: B\n- delegates to a risk persona\n")
	if !strings.Contains(prose, "conservative") {
		t.Errorf("prose = %q", prose)
	}
	if len(fields) != 1 || fields[0].Name != "grade" || fields[0].Value != "B" {
		t.Errorf("fields = %+v", fields)
	}
	if len(criteria) != 1 || criteria[0] != "delegates to a risk persona" {
		t.Errorf("criteria = %+v", criteria)
	}
}

func TestGradeStructurallyByContainment(t *testing.T) {
	pass, reason := gradeStructurally([]expectedField{{Name: "process", Value: "Underwriting"}},
		"[Runtime] resolved across processes: Underwriting", nil)
	if pass == nil || !*pass {
		t.Errorf("a value present in the outcome should pass structurally: %s", reason)
	}
	fail, _ := gradeStructurally([]expectedField{{Name: "process", Value: "Nonexistent"}}, "nothing here", nil)
	if fail == nil || *fail {
		t.Error("a value absent from the outcome should fail structurally")
	}
}

// -- the roll-up and diff ----------------------------------------------------

func TestExaminationCountsAndPassed(t *testing.T) {
	e := &Examination{Results: []EvaluationResult{
		{Name: "a", Passed: ptrBool(true)},
		{Name: "b", Passed: ptrBool(false)},
		{Name: "c", Passed: nil, Criteria: []CriterionResult{{Text: "x", Passed: ptrBool(true)}}},
	}}
	counts := e.Counts()
	if counts["examined"] != 3 || counts["passed"] != 1 || counts["failed"] != 1 || counts["ungraded"] != 1 {
		t.Errorf("counts = %+v", counts)
	}
	if e.Passed() {
		t.Error("a suite with a failing evaluation must not pass")
	}
	if counts["criteria"] != 1 || counts["criteria_passed"] != 1 {
		t.Errorf("criteria counts = %+v", counts)
	}
}

func TestExaminationRegressionDiff(t *testing.T) {
	e := &Examination{
		PriorVerdicts: map[string]string{"regressed": "passed", "stuck": "FAILED"},
		Results: []EvaluationResult{
			{Name: "regressed", Passed: ptrBool(false)},
			{Name: "stuck", Passed: ptrBool(false)},
			{Name: "recovered", Passed: ptrBool(true)},
		},
	}
	// recovered was FAILED before, now passed.
	e.PriorVerdicts["recovered"] = "FAILED"
	changes := e.Changes()
	if len(changes["newly failing"]) != 1 || changes["newly failing"][0] != "regressed" {
		t.Errorf("newly failing = %v", changes["newly failing"])
	}
	if len(changes["still failing"]) != 1 || changes["still failing"][0] != "stuck" {
		t.Errorf("still failing = %v", changes["still failing"])
	}
	if len(changes["newly passing"]) != 1 || changes["newly passing"][0] != "recovered" {
		t.Errorf("newly passing = %v", changes["newly passing"])
	}
}

func TestPriorVerdictsRoundTrip(t *testing.T) {
	e := &Examination{RuntimeName: "R", Results: []EvaluationResult{
		{Name: "one", Passed: ptrBool(true), Expected: "x", Outcome: "y"},
		{Name: "two", Passed: ptrBool(false), Expected: "x", Outcome: "y"},
		{Name: "three", Passed: nil, Expected: "x", Outcome: "y"},
	}}
	dir := t.TempDir()
	path := filepath.Join(dir, reportFilename)
	if err := os.WriteFile(path, []byte(e.Render()), 0o644); err != nil {
		t.Fatal(err)
	}
	verdicts := priorVerdicts(path)
	if verdicts["one"] != "passed" || verdicts["two"] != "FAILED" || verdicts["three"] != "ungraded" {
		t.Errorf("prior verdicts not read back through the codec: %+v", verdicts)
	}
	if priorVerdicts(filepath.Join(dir, "nonexistent.md")) != nil {
		t.Error("a missing report should read as no history (nil)")
	}
}

// -- full offline examination ------------------------------------------------

func TestExamineOfflineGradesStructurallyAndWritesReport(t *testing.T) {
	dir := t.TempDir()
	writeEval(t, dir, "pass.md", evalDoc("- process: Underwriting"))        // present in the decision
	writeEval(t, dir, "fail.md", evalDoc("- process: NonexistentProcess"))  // absent
	writeEval(t, dir, "prose.md", evalDoc("The decision should be sound.")) // ungraded offline

	examination, err := (Examiner{}).Examine(buildRuntime(), dir)
	if err != nil {
		t.Fatal(err)
	}
	counts := examination.Counts()
	if counts["passed"] != 1 || counts["failed"] != 1 || counts["ungraded"] != 1 {
		t.Fatalf("offline structural grading = %+v", counts)
	}
	if examination.Passed() {
		t.Error("a suite with a structural failure must not pass")
	}

	// report.md written, and archived under reports/.
	report, err := os.ReadFile(filepath.Join(dir, reportFilename))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(report), "## pass"+verdictSeparator+"passed") {
		t.Errorf("report should carry the verdict headings:\n%s", report)
	}
	archived, _ := filepath.Glob(filepath.Join(dir, reportsDirname, "*.md"))
	if len(archived) == 0 {
		t.Error("the run should be archived under reports/")
	}
}

func TestExamineSecondRunShowsRegressionDiff(t *testing.T) {
	dir := t.TempDir()
	writeEval(t, dir, "eval.md", evalDoc("- process: Underwriting"))
	if _, err := (Examiner{}).Examine(buildRuntime(), dir); err != nil {
		t.Fatal(err)
	}
	// Second run: now a report.md exists, so the report carries a changes section.
	if _, err := (Examiner{}).Examine(buildRuntime(), dir); err != nil {
		t.Fatal(err)
	}
	report, _ := os.ReadFile(filepath.Join(dir, reportFilename))
	if !strings.Contains(string(report), "## Changes Since Last Report") {
		t.Errorf("a second run should diff against the previous report:\n%s", report)
	}
}

func TestExamineRecordsABlockedOutcome(t *testing.T) {
	dir := t.TempDir()
	// A loan over the cap trips a runtime policy -> the cycle is blocked.
	blocked := "# Underwrite a loan\n\n## Context\n\n- loan_amount: 500000\n- debt_to_income: 0.28\n\n## Expected\n\n- outcome: BLOCKED\n"
	writeEval(t, dir, "over_cap.md", blocked)
	examination, err := (Examiner{}).Examine(buildRuntime(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(examination.Results) != 1 || !strings.Contains(examination.Results[0].Outcome, "BLOCKED") {
		t.Errorf("a governed refusal should surface as a BLOCKED outcome: %+v", examination.Results)
	}
}

// -- model-graded examination ------------------------------------------------

func TestExamineWithModelGradesProseAndRubric(t *testing.T) {
	dir := t.TempDir()
	writeEval(t, dir, "eval.md", evalDoc("The loan should be underwritten conservatively.\n\n- delegates to a risk persona"))

	rt := buildRuntime()
	// A bound model lights up the judged reasoning stages too, so replies are
	// consumed in no fixed order relative to grading; a Default that reads as
	// "passed" for JudgeDecisionQuality (and is harmless to the reasoning
	// signatures, which read their own fields) keeps the test deterministic.
	rt.LM = &ScriptedLM{Default: Reply("passed", "yes", "rationale", "graded ok")}

	examination, err := (Examiner{}).Examine(rt, dir)
	if err != nil {
		t.Fatal(err)
	}
	result := examination.Results[0]
	if result.Passed == nil || !*result.Passed {
		t.Fatalf("a model-approved evaluation should pass: %+v", result)
	}
	if len(result.Criteria) != 1 || result.Criteria[0].Passed == nil || !*result.Criteria[0].Passed {
		t.Errorf("the rubric criterion should be graded and pass: %+v", result.Criteria)
	}
}

// -- comparison --------------------------------------------------------------

func TestCompareRefusesOffline(t *testing.T) {
	dir := t.TempDir()
	writeEval(t, dir, "eval.md", evalDoc("- process: Underwriting"))
	if _, err := (Examiner{}).Compare(buildRuntime(), buildRuntime(), dir, nil); err == nil {
		t.Error("compare offline must refuse -- a preference nobody made is never written down")
	}
}

func TestCompareWithAModelPrefersAndWritesReport(t *testing.T) {
	dir := t.TempDir()
	writeEval(t, dir, "eval.md", evalDoc("- process: Underwriting"))
	a, b := buildRuntime(), buildRuntime()
	a.Name, b.Name = "A-stack", "B-stack"
	judge := &ScriptedLM{Replies: []string{Reply("preference", "A", "rationale", "A reasons more carefully")}}

	comparison, err := (Examiner{}).Compare(a, b, dir, judge)
	if err != nil {
		t.Fatal(err)
	}
	if len(comparison.Results) != 1 || comparison.Results[0].Preference != "A" {
		t.Fatalf("the judge's preference should be recorded: %+v", comparison.Results)
	}
	report, err := os.ReadFile(filepath.Join(dir, comparisonFilename))
	if err != nil || !strings.Contains(string(report), "Preferred A: 1") {
		t.Errorf("comparison.md should carry the roll-up:\n%s (err=%v)", report, err)
	}
}

func TestJudgePreferenceParsing(t *testing.T) {
	cases := []struct {
		reply string
		want  string
	}{
		{"A", "A"},
		{"B", "B"},
		{"tie", "tie"},
		{"neither is better", "tie"},
		{"purple", "tie"}, // unreadable -> tie
	}
	for _, c := range cases {
		lm := &ScriptedLM{Replies: []string{Reply("preference", c.reply, "rationale", "because")}}
		got, _ := judgePreference(lm, "expectation", "out A", "out B")
		if got != c.want {
			t.Errorf("judgePreference(%q) = %q, want %q", c.reply, got, c.want)
		}
	}
}
