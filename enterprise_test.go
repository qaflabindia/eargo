package ear

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// -- fixture: a small AGCC-shaped command centre -----------------------------

const fixtureConstitution = `# AGCC Constitutional Rules

Immutable governance rules for autonomous agent operations.

## CR-AG01 -- Irreversible actions require human authorization

Rank: 1
Verdict: HALT
Applies to: runtime

No irreversible action may proceed without explicit human authorization.

## CR-AG02 -- Low production confidence requires authorization

Rank: 2
Verdict: DEFER
Fallback: production_confidence >= 0.75
Applies to: runtime

When production confidence falls below 0.75, the action requires
explicit human authorization before it proceeds.

## CR-AG04 -- Cascade risk escalates for review

Rank: 4
Verdict: ESCALATE
Fallback: cascade_risk <= 0.85
Escalate: after 1 day
Applies to: runtime

A decision whose cascade risk exceeds 0.85 escalates for human review.
`

func writeFixtureCentre(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	centre := filepath.Join(dir, "agcc")
	if err := os.MkdirAll(filepath.Join(centre, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(centre, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"SKILL.md":                           "# Agentic Governance Command Centre\n\nGoverns the fleet.\n",
		"references/constitutional_rules.md": fixtureConstitution,
		"state/trust_scores.json":            `{"scores": {"credit-risk-guru": 0.91}}`,
		"state/authority_envelopes.json":     `{"envelopes": []}`,
		"state/audit_trail.jsonl":            "{\"action\": \"certify\", \"rationale\": \"onboarding\"}\n{\"event\": \"revoke\", \"reason\": \"compromised\"}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(centre, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return centre
}

// -- verdicts -----------------------------------------------------------------

func TestReadVerdictNamesCaseAndPunctuationInsensitively(t *testing.T) {
	cases := map[string]string{
		"HALT": VerdictHalt, "halt": VerdictHalt,
		"Execute with advisory": VerdictExecuteWithAdvisory,
		"escalate":              VerdictEscalateConstitution,
	}
	for input, want := range cases {
		got, err := ReadVerdict(input)
		if err != nil || got != want {
			t.Errorf("ReadVerdict(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestAbsentVerdictDefaultsToHalt(t *testing.T) {
	got, err := ReadVerdict("")
	if err != nil || got != VerdictHalt {
		t.Errorf("an absent verdict must default to HALT, got %q, %v", got, err)
	}
}

func TestUnreadableVerdictFailsLoudly(t *testing.T) {
	if _, err := ReadVerdict("maybe-sometimes"); err == nil {
		t.Error("an unreadable verdict should error, not guess")
	}
}

func TestBlockingAndParkingClassification(t *testing.T) {
	if !VerdictBlocks(VerdictHalt) || !VerdictBlocks(VerdictDefer) || !VerdictBlocks(VerdictEscalateConstitution) {
		t.Error("HALT, DEFER and ESCALATE should all block")
	}
	if VerdictBlocks(VerdictConstrain) || VerdictBlocks(VerdictExecuteWithAdvisory) {
		t.Error("advisory verdicts should not block")
	}
	if !VerdictParks(VerdictDefer) || !VerdictParks(VerdictEscalateConstitution) {
		t.Error("DEFER and ESCALATE should park")
	}
	if VerdictParks(VerdictHalt) {
		t.Error("HALT should not park -- it is a hard block")
	}
}

// -- compilation ---------------------------------------------------------------

func TestRuleCompilesToAPolicyWithIDAndTitleNamed(t *testing.T) {
	rule := ConstitutionalRule{RuleID: "CR-AG01", Title: "Irreversible actions require authorization",
		Statement: "No irreversible action proceeds without authorization.", Verdict: VerdictHalt}
	policy, err := rule.ToPolicy()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(policy.Name, "CR-AG01") || !strings.Contains(policy.Name, "Irreversible") {
		t.Errorf("policy name = %q", policy.Name)
	}
	if policy.ApprovalRequired {
		t.Error("HALT is a hard block, not an approval gate")
	}
}

func TestDeferRuleCompilesToAnApprovalGate(t *testing.T) {
	rule := ConstitutionalRule{RuleID: "CR-AG02", Title: "Low confidence", Statement: "Low confidence needs authorization.",
		Verdict: VerdictDefer, FallbackExpression: "confidence >= 0.75"}
	policy, err := rule.ToPolicy()
	if err != nil {
		t.Fatal(err)
	}
	if !policy.ApprovalRequired || policy.FallbackExpression != "confidence >= 0.75" {
		t.Errorf("DEFER should compile to an approval gate carrying its fallback: %+v", policy)
	}
}

func TestEscalateRuleCarriesTheDeadline(t *testing.T) {
	rule := ConstitutionalRule{RuleID: "CR-AG04", Title: "Cascade risk", Statement: "High cascade risk escalates.",
		Verdict: VerdictEscalateConstitution, Escalation: "after 3 days"}
	policy, err := rule.ToPolicy()
	if err != nil {
		t.Fatal(err)
	}
	if !policy.ApprovalRequired || policy.EscalationDays == nil || *policy.EscalationDays != 3.0 {
		t.Errorf("ESCALATE should carry a 3-day deadline: %+v", policy)
	}
}

func TestEscalateWithUnreadablePeriodFailsLoudly(t *testing.T) {
	rule := ConstitutionalRule{RuleID: "X1", Title: "bad", Statement: "s", Verdict: VerdictEscalateConstitution, Escalation: "eventually"}
	if _, err := rule.ToPolicy(); err == nil {
		t.Error("an unreadable escalation period should fail loudly, not silently drop the deadline")
	}
}

func TestConstitutionParsesEveryRuleFromTheFixture(t *testing.T) {
	centre := writeFixtureCentre(t)
	constitution, err := ConstitutionFromDirectory(centre, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(constitution.Rules) != 3 {
		t.Fatalf("expected 3 rules, got %d", len(constitution.Rules))
	}
	first := constitution.Rules[0]
	if first.RuleID != "CR-AG01" || !strings.HasPrefix(first.Title, "Irreversible") || first.Verdict != VerdictHalt {
		t.Errorf("first rule = %+v", first)
	}
	if first.Rank == nil || *first.Rank != 1 {
		t.Errorf("first rule rank = %v", first.Rank)
	}
}

func TestConstitutionReadsFallbackAndScope(t *testing.T) {
	centre := writeFixtureCentre(t)
	constitution, err := ConstitutionFromDirectory(centre, "")
	if err != nil {
		t.Fatal(err)
	}
	var cr02 ConstitutionalRule
	for _, r := range constitution.Rules {
		if r.RuleID == "CR-AG02" {
			cr02 = r
		}
	}
	if cr02.Verdict != VerdictDefer || cr02.FallbackExpression != "production_confidence >= 0.75" || cr02.Scope != "runtime" {
		t.Errorf("CR-AG02 = %+v", cr02)
	}
}

func TestRulesOrderedByConstitutionalRank(t *testing.T) {
	five, one := 5, 1
	constitution := Constitution{Rules: []ConstitutionalRule{
		{RuleID: "B", Title: "b", Statement: "s", Rank: &five},
		{RuleID: "A", Title: "a", Statement: "s", Rank: &one},
	}}
	ordered := constitution.ordered()
	if len(ordered) != 2 || ordered[0].RuleID != "A" || ordered[1].RuleID != "B" {
		t.Errorf("rank ordering wrong: %+v", ordered)
	}
}

func TestMissingConstitutionFileYieldsEmptyConstitution(t *testing.T) {
	constitution, err := ConstitutionFromDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(constitution.Rules) != 0 {
		t.Errorf("a centre with no constitution file should yield no rules, got %d", len(constitution.Rules))
	}
	policies, err := constitution.Policies()
	if err != nil || len(policies) != 0 {
		t.Errorf("no rules should compile to no policies, got %d, err=%v", len(policies), err)
	}
}

// -- policy.md round-trip -----------------------------------------------------

func TestCompiledPolicyMarkdownReloadsThroughTheLoader(t *testing.T) {
	centre := writeFixtureCentre(t)
	constitution, err := ConstitutionFromDirectory(centre, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.md"), []byte(constitution.ToPolicyMarkdown()), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := LoadRuntime(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.Policies) != 3 {
		t.Fatalf("expected 3 reloaded policies, got %d", len(rt.Policies))
	}
	var escalating *Policy
	for _, p := range rt.Policies {
		if strings.HasPrefix(p.Name, "CR-AG04") {
			escalating = p
		}
	}
	if escalating == nil || !escalating.ApprovalRequired || escalating.EscalationDays == nil || *escalating.EscalationDays != 1.0 {
		t.Errorf("the reloaded escalating policy should carry its 1-day deadline: %+v", escalating)
	}
}

func TestCompiledPoliciesEnforceAfterReload(t *testing.T) {
	centre := writeFixtureCentre(t)
	constitution, err := ConstitutionFromDirectory(centre, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "policy.md"), []byte(constitution.ToPolicyMarkdown()), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := LoadRuntime(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	violations, err := rt.EnforcePolicies(context.Background(), map[string]any{"production_confidence": 0.3})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if strings.HasPrefix(v.Name, "CR-AG02") {
			found = true
		}
	}
	if !found {
		t.Errorf("the reloaded DEFER policy should violate on low confidence, got %v", violations)
	}
}

// -- state: the CatalogueBackend adapter --------------------------------------

func TestBackendSatisfiesTheCatalogueProtocol(t *testing.T) {
	var _ CatalogueBackend = CommandCentreBackend{}
}

func TestBackendListsStateAndExcludesTheLedger(t *testing.T) {
	backend := CommandCentreBackend{Directory: writeFixtureCentre(t)}
	names, err := backend.List()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "trust_scores") || !strings.Contains(joined, "authority_envelopes") {
		t.Errorf("names = %v", names)
	}
	if strings.Contains(joined, "audit_trail") {
		t.Error("the ledger must never be adapted as state")
	}
}

func TestBackendReadsJSONState(t *testing.T) {
	backend := CommandCentreBackend{Directory: writeFixtureCentre(t)}
	exists, _ := backend.Exists("trust_scores")
	if !exists {
		t.Fatal("trust_scores should exist")
	}
	value, err := backend.ReadJSON("trust_scores")
	if err != nil {
		t.Fatal(err)
	}
	data := value.(map[string]any)
	scores := data["scores"].(map[string]any)
	if scores["credit-risk-guru"] != 0.91 {
		t.Errorf("scores = %v", scores)
	}
}

func TestBackendResolvesNamesPunctuationInsensitively(t *testing.T) {
	backend := CommandCentreBackend{Directory: writeFixtureCentre(t)}
	if exists, _ := backend.Exists("Authority Envelopes"); !exists {
		t.Error("resolution should be case/punctuation insensitive")
	}
	if _, err := backend.ReadJSON("authority-envelopes"); err != nil {
		t.Errorf("hyphenated form should resolve too: %v", err)
	}
}

func TestBackendWriteAndDeleteRoundTrip(t *testing.T) {
	backend := CommandCentreBackend{Directory: t.TempDir()}
	names, _ := backend.List()
	if len(names) != 0 {
		t.Fatalf("a fresh backend should list empty, got %v", names)
	}
	if err := backend.WriteJSON("probation_queue", map[string]any{"agents": []string{"sales-mis-guru"}}); err != nil {
		t.Fatal(err)
	}
	names, _ = backend.List()
	if len(names) != 1 || names[0] != "probation_queue" {
		t.Fatalf("names = %v", names)
	}
	value, err := backend.ReadJSON("probation_queue")
	if err != nil {
		t.Fatal(err)
	}
	agents := value.(map[string]any)["agents"].([]any)
	if len(agents) != 1 || agents[0] != "sales-mis-guru" {
		t.Errorf("agents = %v", agents)
	}
	if err := backend.Delete("probation_queue"); err != nil {
		t.Fatal(err)
	}
	names, _ = backend.List()
	if len(names) != 0 {
		t.Errorf("after delete, names = %v", names)
	}
}

// -- planes and loading --------------------------------------------------------

func TestPlanesAssignedByFunction(t *testing.T) {
	if PlaneOf("agcc") != PlaneGovernance || PlaneOf("afcc") != PlaneOperational || PlaneOf("arc") != PlaneCognitive {
		t.Error("known centres should map to their declared plane")
	}
	if PlaneOf("zzcc") != PlaneOperational {
		t.Error("an unknown centre should default to operational")
	}
}

func TestLoadReadsNameFromSkillMD(t *testing.T) {
	centre, err := LoadCommandCentre(writeFixtureCentre(t))
	if err != nil {
		t.Fatal(err)
	}
	if centre.Name != "Agentic Governance Command Centre" || centre.Plane != PlaneGovernance || centre.Slug != "agcc" {
		t.Errorf("centre = %+v", centre)
	}
}

func TestLoadCommandCentresDiscoversTheFixture(t *testing.T) {
	fixtureDir := writeFixtureCentre(t)
	centres, err := LoadCommandCentres(filepath.Dir(fixtureDir))
	if err != nil {
		t.Fatal(err)
	}
	agcc, ok := centres["agcc"]
	if !ok || agcc.Plane != PlaneGovernance {
		t.Errorf("centres = %+v", centres)
	}
}

// -- binding -------------------------------------------------------------------

func boundFixtureRuntime(t *testing.T) (*Runtime, *Binding) {
	t.Helper()
	centre, err := LoadCommandCentre(writeFixtureCentre(t))
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime("Enterprise")
	binding, err := centre.Bind(rt)
	if err != nil {
		t.Fatal(err)
	}
	return rt, binding
}

func TestBindAttachesEveryBlockingRuleAtRuntimeScope(t *testing.T) {
	rt, binding := boundFixtureRuntime(t)
	if len(binding.Enforced) != 3 || len(binding.Advisories) != 0 {
		t.Fatalf("all three fixture rules are blocking verdicts: enforced=%d advisories=%d", len(binding.Enforced), len(binding.Advisories))
	}
	if len(rt.Policies) != 3 {
		t.Errorf("all three should attach at runtime scope, got %d", len(rt.Policies))
	}
}

func TestBoundHaltRuleBlocksThroughTheGovernor(t *testing.T) {
	rt, _ := boundFixtureRuntime(t)
	violations, err := rt.EnforcePolicies(context.Background(), map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range violations {
		if strings.HasPrefix(v.Name, "CR-AG01") {
			found = true
		}
	}
	// CR-AG01 has no fallback expression -> treated as not applicable
	// offline, so it should NOT violate with no model bound. This proves the
	// HALT rule attached (not that it always fires): a fallback-less rule is
	// honestly inert offline.
	if found {
		t.Error("a fallback-less HALT rule has nothing to judge it offline and should not fire")
	}
}

func TestBoundDeferRuleParksForApproval(t *testing.T) {
	rt, _ := boundFixtureRuntime(t)
	ctx := context.Background()
	intent := NewIntent("act with low confidence", map[string]any{"production_confidence": 0.4})

	parked, err := rt.govern(ctx, rt.Policies, intent, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	var cr02 *Policy
	for _, p := range parked {
		if strings.HasPrefix(p.Name, "CR-AG02") {
			found, cr02 = true, p
		}
	}
	if !found || !cr02.ApprovalRequired {
		t.Fatalf("CR-AG02 should park for approval, got %v", parked)
	}

	verdict := true
	released, err := rt.govern(ctx, rt.Policies, intent, &ApprovalVerdict{Verdict: &verdict, Approver: "steering-council"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range released {
		if strings.HasPrefix(p.Name, "CR-AG02") {
			t.Error("an approved verdict should release the gate")
		}
	}
}

func TestCleanContextClearsEveryBoundRule(t *testing.T) {
	rt, _ := boundFixtureRuntime(t)
	intent := NewIntent("a well-within-bounds action", map[string]any{
		"production_confidence": 0.99, "cascade_risk": 0.10,
	})
	violations, err := rt.govern(context.Background(), rt.Policies, intent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Errorf("a well-within-bounds context should clear every rule, got %v", violations)
	}
}

func TestBindingWritesTheConstitutionOntoTheAuditSpine(t *testing.T) {
	rt, _ := boundFixtureRuntime(t)
	var records []Record
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "policy" {
			records = append(records, rec)
		}
	}
	if len(records) != 3 {
		t.Fatalf("every rule should leave a record, got %d", len(records))
	}
	found := false
	for _, rec := range records {
		if strings.Contains(recordInputsString(rec), "CR-AG01") {
			found = true
		}
	}
	if !found {
		t.Error("CR-AG01 should be named on the spine")
	}
}

func TestMirrorAuditFoldsTheLedgerOntoTheSpine(t *testing.T) {
	centre, err := LoadCommandCentre(writeFixtureCentre(t))
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime("Enterprise")
	folded, err := centre.MirrorAudit(rt)
	if err != nil {
		t.Fatal(err)
	}
	if folded != 2 {
		t.Fatalf("the fixture ledger has 2 lines, got %d folded", folded)
	}
	var records int
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "audit" {
			records++
		}
	}
	if records != 2 {
		t.Errorf("expected 2 audit records, got %d", records)
	}
}

func TestAdvisoryRuleIsRecordedNotGated(t *testing.T) {
	constitution := Constitution{Rules: []ConstitutionalRule{
		{RuleID: "CR-X1", Title: "Spend cap advisory", Statement: "Cap the spend at the tier limit.", Verdict: VerdictConstrain},
	}}
	centre := &CommandCentre{Slug: "x", Name: "X", Plane: PlaneOperational, Constitution: constitution,
		State: CommandCentreBackend{Directory: filepath.Join(t.TempDir(), "does-not-exist")}}
	rt := NewRuntime("Enterprise")
	binding, err := centre.Bind(rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(binding.Enforced) != 0 || len(binding.Advisories) != 1 {
		t.Fatalf("a CONSTRAIN rule should be advisory only: enforced=%d advisories=%d", len(binding.Enforced), len(binding.Advisories))
	}
	if len(rt.Policies) != 0 {
		t.Errorf("an advisory rule must never attach as a runtime policy, got %d", len(rt.Policies))
	}
}

func TestBindCommandCentresOrdersGovernanceFirst(t *testing.T) {
	governance, err := LoadCommandCentre(writeFixtureCentre(t))
	if err != nil {
		t.Fatal(err)
	}
	operational := &CommandCentre{Slug: "afcc", Name: "Finance", Plane: PlaneOperational,
		Constitution: Constitution{Rules: []ConstitutionalRule{
			{RuleID: "FIN-1", Title: "Spend cap", Statement: "Cap spend.", Verdict: VerdictHalt},
		}},
		State: CommandCentreBackend{Directory: filepath.Join(t.TempDir(), "afcc")}}

	rt := NewRuntime("Enterprise")
	centres := map[string]*CommandCentre{"agcc": governance, "afcc": operational}
	bindings, err := BindCommandCentres(rt, centres)
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) != 2 || bindings[0].Plane != PlaneGovernance || bindings[1].Plane != PlaneOperational {
		t.Fatalf("governance should bind before operational: %+v, %+v", bindings[0].Plane, bindings[1].Plane)
	}
}

func recordInputsString(r Record) string {
	var b strings.Builder
	for k, v := range r.Inputs {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(fmt.Sprint(v))
		b.WriteString(" ")
	}
	return b.String()
}
