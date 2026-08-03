package ear

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const afccSkillMD = `---
name: Agentic Finance Command Centre
slug: afcc
plane: operational
org: acme-corp
fiscal year start: 2026-04-01
fiscal year end: 2027-03-31
---

# Agentic Finance Command Centre (AFCC)

Approve, hold, or escalate expenditure conservatively. Prefer holding a
questionable expense over approving one that breaches budget or control,
and always name the decisive factor -- the budget line, the control, or the
missing document -- behind every decision. Speak to requesters in plain
terms, never in internal control jargon.

## Capabilities

The skills the finance persona reasons with, one per subsection.

### classify_expense

Read the expense's amount, vendor and description from the intent's
context. Classify it against the expense taxonomy into a category
(travel, software, capital, services or other) and say which category and
why in one sentence.

### check_budget

Compare the expense amount against the remaining budget for its category.
State whether the category has enough remaining budget, and by how much it
is over if it does not.

### decide_expense

Given the classification and the budget check, decide approve, hold, or
escalate. Approve only when budget remains and no control is violated; hold
when a document is missing; escalate when the amount is over budget or above
the approval threshold. Name the decisive factor.

### write_requester_note

Draft a short, courteous note to the requester stating the decision and its
main reason, in plain English with no internal control jargon.

## Procedures

The centre's procedures, compiled to workflows whose steps delegate to the
finance persona.

### Expenditure Approval Workflow

1. Classify the expense against the taxonomy.
2. Check the amount against the remaining category budget.
3. Decide approve, hold, or escalate against budget and controls.
4. Write the requester note announcing the decision.

## Triggers

- Any expense, invoice, or purchase-order approval request.
- Any expenditure above the category budget or the approval threshold.
- Any payment to a vendor not in the approved registry.
`

const afccConstitution = `# AFCC Constitutional Rules

Immutable financial-governance rules, ranked by constitutional priority.

## CR-FIN-01 -- No payment to an unregistered vendor

Rank: 1
Verdict: HALT
Applies to: runtime

No payment may be made to a vendor absent from the approved vendor registry.

## CR-FIN-02 -- Expenditure must stay within category budget

Rank: 2
Verdict: DEFER
Fallback: expense_amount <= remaining_budget
Applies to: runtime

An expense that exceeds the remaining budget for its category requires
explicit human authorization before it proceeds.

## CR-FIN-03 -- Large expenditure requires human approval

Rank: 3
Verdict: DEFER
Fallback: expense_amount <= 25000
Applies to: runtime

Any single expenditure above $25,000 must be approved by a human before it
proceeds.

## CR-FIN-04 -- No expenditure without supporting documents

Rank: 4
Verdict: HALT
Fallback: documents_complete
Applies to: runtime

No expenditure proceeds while its supporting documents are incomplete.

## CR-FIN-05 -- Segregation of duties

Rank: 5
Verdict: ESCALATE
Escalate: after 2 days
Applies to: runtime

The agent that requested an expense may not also approve it.
`

func writeAFCCFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	centre := filepath.Join(dir, "afcc")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(centre, "references"), 0o755))
	must(os.WriteFile(filepath.Join(centre, "SKILL.md"), []byte(afccSkillMD), 0o644))
	must(os.WriteFile(filepath.Join(centre, "references", "constitutional_rules.md"), []byte(afccConstitution), 0o644))
	must(os.WriteFile(filepath.Join(centre, "references", "expense-taxonomy.md"), []byte("# Expense Taxonomy\n\nTravel, software, capital, services, other.\n"), 0o644))
	must(os.WriteFile(filepath.Join(centre, "references", "approval-matrix.md"), []byte("# Approval Matrix\n\nWho approves what.\n"), 0o644))
	return centre
}

func TestCompileWritesTheFullStack(t *testing.T) {
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeAFCCFixture(t), out, true)
	if err != nil {
		t.Fatal(err)
	}
	if stack == nil || stack.Directory != out {
		t.Fatalf("stack = %+v", stack)
	}
	for _, filename := range []string{"skills.md", "persona.md", "policy.md", "workflow.md", "process.md", "memory.md"} {
		if _, err := os.Stat(filepath.Join(out, filename)); err != nil {
			t.Errorf("%s should exist: %v", filename, err)
		}
	}
}

func TestCapabilitiesBecomeSkills(t *testing.T) {
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeAFCCFixture(t), out, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"classify_expense", "check_budget", "decide_expense", "write_requester_note"}
	if len(stack.Skills) != len(want) {
		t.Fatalf("skills = %v", stack.Skills)
	}
	for i, name := range want {
		if stack.Skills[i] != name {
			t.Errorf("skills[%d] = %q, want %q", i, stack.Skills[i], name)
		}
	}
	data, _ := os.ReadFile(filepath.Join(out, "skills.md"))
	text := string(data)
	if !strings.Contains(text, "## classify_expense") || !strings.Contains(text, "expense taxonomy") {
		t.Errorf("skills.md:\n%s", text)
	}
}

func TestProceduresBecomeAWorkflowDelegatedToThePersona(t *testing.T) {
	out := t.TempDir()
	if _, err := CompileCommandCentre(writeAFCCFixture(t), out, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(out, "workflow.md"))
	workflow := string(data)
	if !strings.Contains(workflow, "## Expenditure Approval Workflow") {
		t.Errorf("workflow.md:\n%s", workflow)
	}
	if got := strings.Count(workflow, "(Finance Operator)"); got != 4 {
		t.Errorf("every step should delegate to the compiled persona, got %d occurrences", got)
	}
}

func TestConstitutionBecomesPolicyMD(t *testing.T) {
	out := t.TempDir()
	if _, err := CompileCommandCentre(writeAFCCFixture(t), out, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(out, "policy.md"))
	policy := string(data)
	if !strings.Contains(policy, "CR-FIN-01") || !strings.Contains(policy, "Applies to: runtime") {
		t.Errorf("policy.md:\n%s", policy)
	}
}

func TestReferencesBecomeKnowledgeDocuments(t *testing.T) {
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeAFCCFixture(t), out, false)
	if err != nil {
		t.Fatal(err)
	}
	knowledge := map[string]bool{}
	for _, name := range stack.Knowledge {
		knowledge[name] = true
	}
	if !knowledge["expense-taxonomy.md"] || !knowledge["approval-matrix.md"] || len(knowledge) != 2 {
		t.Fatalf("knowledge = %v", stack.Knowledge)
	}
	if _, err := os.Stat(filepath.Join(out, "knowledge", "expense-taxonomy.md")); err != nil {
		t.Error("expense-taxonomy.md should be copied into knowledge/")
	}
	// The constitution is compiled to policy.md, never duplicated as knowledge.
	if _, err := os.Stat(filepath.Join(out, "knowledge", "constitutional_rules.md")); err == nil {
		t.Error("constitutional_rules.md must never be duplicated into knowledge/")
	}
	data, _ := os.ReadFile(filepath.Join(out, "memory.md"))
	if !strings.Contains(string(data), "knowledge/expense-taxonomy.md") {
		t.Error("memory.md should declare the knowledge sources")
	}
}

func TestFrontmatterOrgBecomesTenant(t *testing.T) {
	out := t.TempDir()
	if _, err := CompileCommandCentre(writeAFCCFixture(t), out, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(out, "tenant.md"))
	tenant := string(data)
	if !strings.Contains(tenant, "Org id: acme-corp") || !strings.Contains(tenant, "Fiscal year start: 2026-04-01") {
		t.Errorf("tenant.md:\n%s", tenant)
	}
}

func TestTriggersProseFoldsIntoThePersonaNotDropped(t *testing.T) {
	out := t.TempDir()
	if _, err := CompileCommandCentre(writeAFCCFixture(t), out, false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(out, "persona.md"))
	persona := string(data)
	if !strings.Contains(persona, "Triggers:") || !strings.Contains(persona, "purchase-order approval request") {
		t.Fatalf("persona.md should fold the Triggers section in:\n%s", persona)
	}
	// ...and folded as prose, never as bullets (which the loader would read as
	// skill references).
	_, after, found := strings.Cut(persona, "## Finance Operator")
	if !found {
		t.Fatal("persona.md should carry the ## Finance Operator heading")
	}
	body, _, _ := strings.Cut(after, "Skills:")
	if strings.Contains(body, "\n- ") {
		t.Errorf("folded content must be prose, never bullets:\n%s", body)
	}
}

func TestCompiledStackLoadsAndEnforcesItsConstitution(t *testing.T) {
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeAFCCFixture(t), out, true)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := stack.Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.Policies) != 5 || len(rt.Processes) != 1 {
		t.Fatalf("policies=%d processes=%d", len(rt.Policies), len(rt.Processes))
	}

	// An expense above $25,000 parks under CR-FIN-03 on the compiled stack.
	intent := NewIntent("approve a large expense", map[string]any{
		"expense_amount": 40000.0, "remaining_budget": 90000.0, "documents_complete": true,
	})
	parked, err := rt.EnforcePolicies(context.Background(), intent.Context)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range parked {
		if strings.HasPrefix(p.Name, "CR-FIN-03") {
			found = true
		}
	}
	if !found {
		t.Errorf("a large expense should violate/park under CR-FIN-03, got %v", parked)
	}
}

func TestCompiledStackClearsACleanExpense(t *testing.T) {
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeAFCCFixture(t), out, false)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := stack.Load("")
	if err != nil {
		t.Fatal(err)
	}
	violations, err := rt.EnforcePolicies(context.Background(), map[string]any{
		"expense_amount": 1200.0, "remaining_budget": 90000.0, "documents_complete": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Errorf("a small, in-budget, documented expense should clear every rule, got %v", violations)
	}
}

func TestMappingReportNamesEveryProducedFile(t *testing.T) {
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeAFCCFixture(t), out, false)
	if err != nil {
		t.Fatal(err)
	}
	if stack.Mapping["policy.md"] != "references/constitutional_rules.md" {
		t.Errorf("policy.md mapping = %q", stack.Mapping["policy.md"])
	}
	if stack.Mapping["skills.md"] != "SKILL.md ## Capabilities" {
		t.Errorf("skills.md mapping = %q", stack.Mapping["skills.md"])
	}
	if _, ok := stack.Mapping["workflow.md"]; !ok {
		t.Error("workflow.md should be named in the mapping report")
	}
}

func TestCentreWithoutProceduresStillCompilesARunnableWorkflow(t *testing.T) {
	dir := t.TempDir()
	centre := filepath.Join(dir, "minc")
	if err := os.MkdirAll(filepath.Join(centre, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: Minimal Centre\n---\n\n# Minimal Centre\n\nDo the work.\n\n" +
		"## Capabilities\n\n### do_it\n\nDo the one thing.\n"
	if err := os.WriteFile(filepath.Join(centre, "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := "# Rules\n\n## CR-M1 -- Always audit\n\nVerdict: HALT\n\nRecord before acting.\n"
	if err := os.WriteFile(filepath.Join(centre, "references", "constitutional_rules.md"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	stack, err := CompileCommandCentre(centre, out, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(stack.Workflows) != 1 {
		t.Fatalf("a capabilities-only centre should still yield one workflow, got %d", len(stack.Workflows))
	}
	rt, err := stack.Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.Processes) == 0 {
		t.Error("the compiled stack should load with a runnable process")
	}
}

func TestCompilerReusedAcrossCentresAGCCDegradesToOneWorkflow(t *testing.T) {
	// AGCC has a constitution but no capabilities/procedures, so it degrades to
	// a single delegating workflow.
	out := t.TempDir()
	stack, err := CompileCommandCentre(writeFixtureCentre(t), out, true)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := stack.Load("")
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.Policies) != 3 { // the smaller 3-rule AGCC fixture used elsewhere in this package
		t.Fatalf("expected 3 policies from the AGCC fixture, got %d", len(rt.Policies))
	}
	if len(stack.Workflows) != 1 {
		t.Errorf("a centre with no capabilities/procedures should still yield one workflow, got %d", len(stack.Workflows))
	}
}
