package ear

import (
	"errors"
	"strings"
	"testing"
)

// All offline: the Evolver's gates are code -- default-deny, prohibition over
// allow-list, the explanation/approval/sandbox/rollback/evaluation
// requirements, rollback on a failed evaluation or a crashed apply -- and every
// verdict is an `evolution` trail record. No model is ever needed to enforce a
// fence.

func fullPolicy() *EvolutionPolicy {
	p := NewEvolutionPolicy()
	p.AllowedChanges = []string{"skill_prompt", "skill_creation", "strategy", "workflow_branch", "validation_rule", "tool_adapter"}
	p.ProhibitedChanges = []string{"hard_policy", "approval_authority", "audit_logging", "data_access_boundary"}
	p.RequireHumanApprovalFor = []string{"generated_code", "workflow_structure", "production_promotion"}
	return p
}

// permissivePolicy relaxes every requirement (a bare literal, so the four bools
// are off) so individual gates can be turned back on one at a time.
func permissivePolicy() *EvolutionPolicy {
	return &EvolutionPolicy{
		AllowedChanges:    []string{"skill_prompt", "tool_adapter"},
		ProhibitedChanges: []string{"hard_policy"},
	}
}

func evoChange(kind, explanation string) EvolutionChange {
	return EvolutionChange{Kind: kind, Name: "risk_grade", Description: "rewrite the prompt", Explanation: explanation}
}

func skillPromptChange() EvolutionChange {
	return evoChange("skill_prompt", "tightens the grading prose")
}

func verdict(v bool, approver string) *ApprovalVerdict {
	return &ApprovalVerdict{Verdict: &v, Approver: approver}
}

func passing() (bool, error) { return true, nil }
func failing() (bool, error) { return false, nil }

func noop() error { return nil }

func evolutionRecords(rt *Runtime) []Record {
	var out []Record
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "evolution" {
			out = append(out, rec)
		}
	}
	return out
}

func lastEvolutionRecord(t *testing.T, rt *Runtime) Record {
	t.Helper()
	records := evolutionRecords(rt)
	if len(records) == 0 {
		t.Fatal("no evolution records on the trail")
	}
	return records[len(records)-1]
}

// -- the policy's verdicts ---------------------------------------------------

func TestPolicyIsDefaultDenyForUnlistedKinds(t *testing.T) {
	p := fullPolicy()
	if !p.Permits("skill_prompt") {
		t.Error("an allowed kind should be permitted")
	}
	if p.Permits("persona_rewrite") {
		t.Error("an unlisted kind must be refused")
	}
	if !strings.Contains(p.Refusal("persona_rewrite"), "default-deny") {
		t.Errorf("refusal should name the default-deny posture: %q", p.Refusal("persona_rewrite"))
	}
}

func TestProhibitionWinsEvenOverTheAllowList(t *testing.T) {
	p := &EvolutionPolicy{AllowedChanges: []string{"audit_logging"}, ProhibitedChanges: []string{"audit_logging"}}
	if p.Permits("audit_logging") {
		t.Error("a prohibited kind must be refused even when also allowed")
	}
	if !strings.Contains(p.Refusal("audit_logging"), "prohibited") {
		t.Errorf("refusal should name the prohibition: %q", p.Refusal("audit_logging"))
	}
}

func TestKindsMatchCaseAndPunctuationInsensitively(t *testing.T) {
	p := fullPolicy()
	if !p.Permits("Skill Prompt") || !p.Permits("skill-prompt") {
		t.Error("kinds should match case- and punctuation-insensitively")
	}
	if p.Permits("Hard Policy") {
		t.Error("a prohibited kind should match insensitively too")
	}
	if !p.NeedsApproval("Generated Code") {
		t.Error("an approval-gated kind should match insensitively")
	}
}

func TestDescribeNamesTheFences(t *testing.T) {
	line := fullPolicy().Describe()
	for _, want := range []string{"skill_prompt", "hard_policy", "sandbox", "rollback", "generated_code"} {
		if !strings.Contains(line, want) {
			t.Errorf("describe() should name %q; got %q", want, line)
		}
	}
}

// -- the Evolver's gates, in order -------------------------------------------

func TestRuntimeWithoutEnableEvolutionRefusesEveryChange(t *testing.T) {
	rt := NewRuntime("closed")
	_, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil)
	var denied *EvolutionDeniedError
	if !errors.As(err, &denied) || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("a runtime without EnableEvolution must refuse, got %T (%v)", err, err)
	}
}

func TestEnableEvolutionLandsOnTheTrail(t *testing.T) {
	rt := NewRuntime("open").EnableEvolution(fullPolicy())
	records := evolutionRecords(rt)
	if len(records) == 0 || !strings.Contains(records[0].Output, "evolution enabled") {
		t.Fatalf("EnableEvolution should record itself on the trail, got %+v", records)
	}
}

func TestProhibitedKindIsDeniedOnTheRecord(t *testing.T) {
	rt := NewRuntime("fenced").EnableEvolution(fullPolicy())
	_, err := rt.Evolve(evoChange("audit_logging", "x"), noop, nil, nil, nil)
	var denied *EvolutionDeniedError
	if !errors.As(err, &denied) || !strings.Contains(err.Error(), "prohibited") {
		t.Fatalf("a prohibited kind must be denied, got %T (%v)", err, err)
	}
	last := lastEvolutionRecord(t, rt)
	if !strings.HasPrefix(last.Output, "DENIED") || last.Inputs["kind"] != "audit_logging" {
		t.Errorf("the denial should be on the record with its kind: %+v", last)
	}
}

func TestMissingExplanationIsDeniedWhenRequired(t *testing.T) {
	p := permissivePolicy()
	p.RequireExplanation = true
	rt := NewRuntime("explain").EnableEvolution(p)
	_, err := rt.Evolve(evoChange("skill_prompt", ""), noop, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "explanation") {
		t.Fatalf("a missing explanation must be denied, got %v", err)
	}
}

func TestApprovalGatedKindParksWithoutAVerdict(t *testing.T) {
	p := permissivePolicy()
	p.AllowedChanges = []string{"generated_code"}
	p.RequireHumanApprovalFor = []string{"generated_code"}
	rt := NewRuntime("gated").EnableEvolution(p)

	_, err := rt.Evolve(evoChange("generated_code", "x"), noop, nil, nil, nil)
	var parked *ApprovalRequiredError
	if !errors.As(err, &parked) {
		t.Fatalf("an approval-gated kind must park, got %T (%v)", err, err)
	}
	if !strings.Contains(lastEvolutionRecord(t, rt).Output, "PENDING") {
		t.Error("the park should be recorded as PENDING")
	}
}

func TestRejectedVerdictDeniesAndApprovedVerdictReleases(t *testing.T) {
	p := permissivePolicy()
	p.AllowedChanges = []string{"generated_code"}
	p.RequireHumanApprovalFor = []string{"generated_code"}
	rt := NewRuntime("gated").EnableEvolution(p)

	_, err := rt.Evolve(evoChange("generated_code", "x"), noop, nil, verdict(false, "reviewer@example.com"), nil)
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("a rejected verdict must deny, got %v", err)
	}

	applied := false
	note, err := rt.Evolve(evoChange("generated_code", "x"), func() error { applied = true; return nil }, nil, verdict(true, "reviewer@example.com"), nil)
	if err != nil {
		t.Fatalf("an approved verdict should release the gate: %v", err)
	}
	if !applied || !strings.Contains(note, "approved by reviewer@example.com") {
		t.Errorf("approved change should apply and name the approver: applied=%v note=%q", applied, note)
	}
}

func TestSandboxRequirementRefusesAnUnconfinedRuntime(t *testing.T) {
	p := permissivePolicy()
	p.RequireSandbox = true
	rt := NewRuntime("bare").EnableEvolution(p)

	_, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "sandbox") {
		t.Fatalf("an unconfined runtime must be refused, got %v", err)
	}

	rt.Sandbox = struct{}{}
	note, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil)
	if err != nil || !strings.Contains(note, "promoted") {
		t.Errorf("a confined runtime should promote: note=%q err=%v", note, err)
	}
}

func TestRollbackRequirementRefusesAOneWayChange(t *testing.T) {
	p := permissivePolicy()
	p.RollbackRequired = true
	rt := NewRuntime("doors").EnableEvolution(p)

	if _, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "rollback") {
		t.Fatalf("a one-way change must be refused, got %v", err)
	}
	if note, err := rt.Evolve(skillPromptChange(), noop, noop, nil, nil); err != nil || !strings.Contains(note, "promoted") {
		t.Errorf("a change with a rollback should promote: note=%q err=%v", note, err)
	}
}

func TestEvaluationRequirementRefusesAnUnevaluatedChange(t *testing.T) {
	p := permissivePolicy()
	p.RequireEvaluation = true
	rt := NewRuntime("graded").EnableEvolution(p)
	if _, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "evaluation") {
		t.Fatalf("an unevaluated change must be refused, got %v", err)
	}
}

func TestFailedEvaluationRollsTheChangeBack(t *testing.T) {
	p := permissivePolicy()
	p.RequireEvaluation = true
	rt := NewRuntime("graded").EnableEvolution(p)

	prompt := "before"
	_, err := rt.Evolve(
		skillPromptChange(),
		func() error { prompt = "after"; return nil },
		func() error { prompt = "before"; return nil },
		nil,
		failing,
	)
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("a failed evaluation must deny, got %v", err)
	}
	if prompt != "before" {
		t.Errorf("a failed evaluation must roll the change back, prompt=%q", prompt)
	}
}

func TestPassingEvaluationPromotesAndRecords(t *testing.T) {
	p := permissivePolicy()
	p.RequireEvaluation = true
	rt := NewRuntime("graded").EnableEvolution(p)

	note, err := rt.Evolve(skillPromptChange(), noop, nil, nil, passing)
	if err != nil {
		t.Fatalf("a passing evaluation should promote: %v", err)
	}
	if !strings.Contains(note, `promoted "risk_grade (skill_prompt)"`) || !strings.Contains(note, "evaluation passed") {
		t.Errorf("promotion note should name the change and the passed evaluation: %q", note)
	}
	if lastEvolutionRecord(t, rt).Output != note {
		t.Error("the promotion should be recorded verbatim on the trail")
	}
}

func TestCrashedApplyRollsBackAndReturnsTheError(t *testing.T) {
	rt := NewRuntime("crash").EnableEvolution(permissivePolicy())
	prompt := "before"
	boom := errors.New("bad rewrite")

	_, err := rt.Evolve(
		skillPromptChange(),
		func() error { prompt = "after"; return boom },
		func() error { prompt = "before"; return nil },
		nil,
		nil,
	)
	if !errors.Is(err, boom) {
		t.Fatalf("a crashed apply should surface its error, got %v", err)
	}
	if prompt != "before" {
		t.Errorf("a crashed apply must roll back, prompt=%q", prompt)
	}
	last := lastEvolutionRecord(t, rt)
	if !strings.HasPrefix(last.Output, "FAILED") || !strings.Contains(last.Output, "rolled back") {
		t.Errorf("the failure should be on the record: %q", last.Output)
	}
}

// -- the protected-core floor ------------------------------------------------

func TestProtectedCoreIsNeverRewritable(t *testing.T) {
	rt := NewRuntime("core").EnableEvolution(permissivePolicy())
	// Even an allowed kind is refused when it targets the scheduler kernel --
	// the floor is checked before the policy, and nothing waives it.
	ch := EvolutionChange{Kind: "skill_prompt", Explanation: "x", Payload: map[string]any{"target": "ear/kernel.go"}}
	_, err := rt.Evolve(ch, noop, noop, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "protected core") {
		t.Fatalf("a change targeting the kernel must be refused, got %v", err)
	}

	// A non-core target clears the floor.
	ch.Payload["target"] = "ear/skill.go"
	if _, err := rt.Evolve(ch, noop, noop, nil, nil); err != nil {
		t.Errorf("a change targeting a non-core file should clear the floor: %v", err)
	}
}

func TestProtectedCoreEvenWithHumanApproval(t *testing.T) {
	p := permissivePolicy()
	p.RequireHumanApprovalFor = []string{"skill_prompt"}
	rt := NewRuntime("core").EnableEvolution(p)
	ch := EvolutionChange{Kind: "skill_prompt", Explanation: "x", Payload: map[string]any{"target": "kernel.go"}}
	// An approving verdict must not resurrect a protected-core edit.
	_, err := rt.Evolve(ch, noop, noop, verdict(true, "boss@example.com"), nil)
	if err == nil || !strings.Contains(err.Error(), "protected core") {
		t.Fatalf("human approval must not waive the protected-core floor, got %v", err)
	}
}

// -- authored in memory.md ---------------------------------------------------

func TestStrategyReadsAnEvolutionSection(t *testing.T) {
	md := "## Evolution\n\n" +
		"The runtime may improve itself within these fences. Trial every change in the sandbox, " +
		"evaluate it before promotion, explain it on the record, and keep a rollback.\n\n" +
		"- Allowed: skill prompt, skill creation, strategy, workflow branch, validation rule, tool adapter\n" +
		"- Prohibited: hard policy, approval authority, audit logging, data access boundary\n" +
		"- Approval required: generated code, workflow structure, production promotion\n"
	p := StrategyFromMarkdown(md).EvolutionPolicy
	if p == nil {
		t.Fatal("the ## Evolution section should parse into a policy")
	}
	if !p.Permits("skill_prompt") || !p.Permits("tool adapter") {
		t.Error("allowed kinds should be permitted")
	}
	if p.Permits("hard_policy") || p.Permits("something_else") {
		t.Error("prohibited and unlisted kinds should be refused")
	}
	if !p.NeedsApproval("production promotion") {
		t.Error("an approval-gated kind should be recognised")
	}
	if !(p.RequireSandbox && p.RequireEvaluation && p.RequireExplanation && p.RollbackRequired) {
		t.Error("the four requirements should default on")
	}
}

func TestStrategyReadsRelaxedRequirementsFromProse(t *testing.T) {
	md := "## Evolution\n\n" +
		"No sandbox is needed and the evaluation is optional; skip the rollback too.\n\n" +
		"- Allowed: skill prompt\n"
	p := StrategyFromMarkdown(md).EvolutionPolicy
	if p == nil {
		t.Fatal("the section should still parse into a policy")
	}
	if p.RequireSandbox || p.RequireEvaluation || p.RollbackRequired {
		t.Error("explicit relaxing language should turn those requirements off")
	}
	if !p.RequireExplanation {
		t.Error("an unrelaxed requirement should stay on")
	}
}

func TestStrategyLeavesPolicyNilWhenEvolutionIsDisabled(t *testing.T) {
	if s := StrategyFromMarkdown("## Evolution\n\nEvolution is disabled in this runtime.\n"); s.EvolutionPolicy != nil {
		t.Error("an explicitly disabled section should leave the policy nil")
	}
	if s := StrategyFromMarkdown("## Model Selection\n\nNo model.\n"); s.EvolutionPolicy != nil {
		t.Error("an absent section should leave the policy nil")
	}
}
