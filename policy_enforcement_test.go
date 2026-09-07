package ear

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A malformed fallback expression must never read as compliance. Before this,
// any error that was not a missing variable returned "complies" with the
// reason attached -- so a policy nobody could evaluate passed governance.
func TestUnevaluableFallbackFailsClosed(t *testing.T) {
	policy := &Policy{Name: "Cap", FallbackExpression: "loan_amount <= 75000 and"}
	complies, rationale := policy.Judge(map[string]any{"loan_amount": 20000})
	if complies {
		t.Fatalf("a fallback that does not parse must fail closed, got complies=true (%s)", rationale)
	}
	if !strings.Contains(rationale, "could not be evaluated") {
		t.Errorf("rationale should say the expression could not be evaluated, got %q", rationale)
	}
}

// A missing fact stays "not applicable" by default -- a policy may genuinely
// govern only some intents -- but a Strict policy fails closed, so a mistyped
// name cannot pass as a clearance.
func TestMissingFactIsNotApplicableUnlessStrict(t *testing.T) {
	lenient := &Policy{Name: "Cap", FallbackExpression: "loan_ammount <= 75000"}
	if complies, rationale := lenient.Judge(map[string]any{"loan_amount": 20000}); !complies {
		t.Errorf("default policy should read a missing fact as not applicable, got blocked (%s)", rationale)
	}

	strict := &Policy{Name: "Cap", FallbackExpression: "loan_ammount <= 75000", Strict: true}
	complies, rationale := strict.Judge(map[string]any{"loan_amount": 20000})
	if complies {
		t.Fatal("a strict policy must fail closed when it cannot be judged")
	}
	if !strings.Contains(rationale, "loan_ammount") {
		t.Errorf("rationale should name the fact the intent must carry, got %q", rationale)
	}
}

func TestDependsOnNamesTheFactsAPolicyReads(t *testing.T) {
	policy := &Policy{FallbackExpression: "loan_amount <= 75000 and debt_to_income < 0.43 and not flagged"}
	got := strings.Join(policy.DependsOn(), ",")
	if got != "loan_amount,debt_to_income,flagged" {
		t.Errorf("DependsOn = %q, want the three context facts in order", got)
	}
	if names := (&Policy{}).DependsOn(); names != nil {
		t.Errorf("a policy with no fallback depends on nothing, got %v", names)
	}
}

func TestEnforceableSeparatesJudgeableFromDecorative(t *testing.T) {
	gate := func(context.Context, PolicyJudge, *Policy, map[string]any) (bool, string, error) {
		return true, "", nil
	}
	cases := []struct {
		name             string
		policy           *Policy
		judgesStatements bool
		want             bool
	}{
		{"fallback, no judge", &Policy{FallbackExpression: "x <= 1"}, false, true},
		{"statement, judge present", &Policy{Statement: "Be fair."}, true, true},
		{"statement, no judge", &Policy{Statement: "Be fair."}, false, false},
		{"neither", &Policy{}, true, false},
		{"own gate needs nothing else", &Policy{Gate: gate}, false, true},
	}
	for _, c := range cases {
		if got, why := c.policy.Enforceable(c.judgesStatements); got != c.want {
			t.Errorf("%s: Enforceable = %v (%s), want %v", c.name, got, why, c.want)
		}
	}
}

// A custom PolicyJudge reads statements just as a bound model does. Reporting
// its policies as unenforced would be a false alarm -- and a warning that
// cries wolf gets ignored when it matters.
func TestCustomJudgeCountsAsAJudgeOfStatements(t *testing.T) {
	policy := &Policy{Name: "Fair Lending", Statement: "Decide only on financial facts."}

	bare := NewRuntime("t")
	bare.AddPolicy(policy)
	if len(bare.UnenforceablePolicies()) != 1 {
		t.Fatal("with only the deterministic judge, a statement-only policy is unenforced")
	}

	judged := NewRuntime("t", WithPolicyJudge(alwaysCompliantJudge{}))
	judged.AddPolicy(policy)
	if got := judged.UnenforceablePolicies(); len(got) != 0 {
		t.Errorf("a custom judge reads the statement; reported unenforced anyway: %v", got)
	}
}

type alwaysCompliantJudge struct{}

func (alwaysCompliantJudge) Judge(context.Context, *Policy, map[string]any) (bool, string, error) {
	return true, "judged", nil
}

// The governance trail must distinguish "judged and compliant" from "nobody
// judged this at all".
func TestGovernRecordsUnenforcedRatherThanComplies(t *testing.T) {
	runtime := NewRuntime("t")
	runtime.ReasoningLog = &ReasoningLog{}
	runtime.AddPolicy(&Policy{Name: "Fair Lending", Statement: "Decide only on financial facts."})

	violations, err := runtime.govern(context.Background(), runtime.Policies, Intent{Text: "underwrite"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatal("an unjudgeable policy is not a violation; it must not block the cycle")
	}
	var output string
	for record := range runtime.ReasoningLog.Records() {
		if record.Stage == "policy" {
			output = record.Output
		}
	}
	if !strings.HasPrefix(output, "UNENFORCED") {
		t.Errorf("trail output = %q, want it to record UNENFORCED, not a pass", output)
	}
}

func TestUnenforceablePoliciesReportsEveryScope(t *testing.T) {
	runtime := NewRuntime("t")
	runtime.AddPolicy(&Policy{Name: "Runtime Wide", Statement: "Be fair."})
	runtime.ToolPolicies = append(runtime.ToolPolicies, &Policy{Name: "Tool Scoped", Statement: "Be careful."})
	workflow := &Workflow{Name: "Underwriting"}
	workflow.AddPolicy(&Policy{Name: "Judged", FallbackExpression: "amount <= 10"})
	workflow.AddPolicy(&Policy{Name: "Workflow Scoped", Statement: "Be quick."})
	runtime.AddProcess(&Process{Name: "P", Workflows: []*Workflow{workflow}})

	got := map[string]string{}
	for _, u := range runtime.UnenforceablePolicies() {
		got[u.Policy.Name] = u.Scope
	}
	want := map[string]string{"Runtime Wide": "runtime", "Tool Scoped": "tool", "Workflow Scoped": "Underwriting"}
	if len(got) != len(want) {
		t.Fatalf("UnenforceablePolicies = %v, want %v", got, want)
	}
	for name, scope := range want {
		if got[name] != scope {
			t.Errorf("%s reported at scope %q, want %q", name, got[name], scope)
		}
	}
}

// Strict must survive the markdown round trip -- it is a governance switch, so
// an author writing it in policy.md has to actually get it.
func TestLoaderReadsStrictAndRoundTripsIt(t *testing.T) {
	dir := copyExampleStack(t)
	writeStackFile(t, dir, "policy.md", `# Policies

## Loan Amount Cap

The requested loan amount must not exceed $75,000.

Fallback: loan_amount <= 75000
Strict: true
Applies to: Underwriting Workflow
`)
	rt, err := LoadRuntime(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	var policy *Policy
	for _, process := range rt.Processes {
		for _, workflow := range process.Workflows {
			for _, p := range workflow.Policies {
				if p.Name == "Loan Amount Cap" {
					policy = p
				}
			}
		}
	}
	if policy == nil {
		t.Fatal("Loan Amount Cap was not loaded onto the workflow")
	}
	if !policy.Strict {
		t.Error("Strict: true was not read from policy.md")
	}
	if !strings.Contains(policy.ToMarkdown(), "Strict: true") {
		t.Errorf("ToMarkdown dropped Strict:\n%s", policy.ToMarkdown())
	}
}

// An unreadable Strict value is an error, not a silent false -- the same rule
// the loader already applies to Approval and Escalate.
func TestLoaderRefusesUnreadableStrictAndMalformedFallback(t *testing.T) {
	for _, c := range []struct{ name, policyMD, want string }{
		{
			"unreadable strict",
			"# Policies\n\n## Cap\n\nFallback: loan_amount <= 75000\nStrict: maybe\nApplies to: runtime\n",
			"unreadable Strict field",
		},
		{
			"malformed fallback",
			"# Policies\n\n## Cap\n\nFallback: loan_amount <= = 75000\nApplies to: runtime\n",
			"not a readable expression",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := copyExampleStack(t)
			writeStackFile(t, dir, "policy.md", c.policyMD)
			_, err := LoadRuntime(dir, "")
			if err == nil {
				t.Fatalf("loading should have failed loudly")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %q, want it to mention %q", err, c.want)
			}
		})
	}
}

func writeStackFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
