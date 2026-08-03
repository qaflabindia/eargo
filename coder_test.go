package ear

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// The invariant under test: model-authored code never runs in the runtime's own
// process. Authoring is judgment (offline it refuses); a deterministic floor
// rejects malformed or dynamic-execution code without running it; the code is
// trialled and later invoked only as a subprocess inside the Sandbox; and the
// whole install walks the Evolver gate, rolling back a change whose trial fails.
// The deterministic gates are exercised with hand-written capabilities; the
// author/review judgment is driven by a ScriptedLM.

const squareSource = "import sys, json\n" +
	"args = json.loads(sys.argv[1]) if len(sys.argv) > 1 else {}\n" +
	"n = args.get('n', 0)\n" +
	"print(json.dumps({'square': n * n}))\n"

func squareCapability() CodeCapability {
	return CodeCapability{
		Name:        "square",
		Description: "square a number",
		Source:      squareSource,
		SampleInput: `{"n": 5}`,
		Expected:    `"square": 25`,
		Explanation: "self-authored to square numbers",
	}
}

func requirePython3(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available -- self-coding validate/trial need it")
	}
}

// codableRuntime is a sandboxed runtime with evolution enabled for the
// code_capability kind.
func codableRuntime(t *testing.T) *Runtime {
	t.Helper()
	sb, err := CreateSandbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sb.Close() })
	rt := NewRuntime("C")
	rt.Sandbox = sb
	policy := NewEvolutionPolicy()
	policy.AllowedChanges = []string{"code_capability"}
	rt.EnableEvolution(policy)
	return rt
}

func hasRecord(rt *Runtime, stage, substr string) bool {
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == stage && strings.Contains(rec.Output, substr) {
			return true
		}
	}
	return false
}

// -- the validation floor: parsing runs no code ------------------------------

func TestValidateAcceptsAWellFormedScript(t *testing.T) {
	requirePython3(t)
	if ok, reason := (Coder{}).Validate(squareCapability()); !ok {
		t.Errorf("a well-formed script should validate: %s", reason)
	}
}

func TestValidateRejectsASyntaxError(t *testing.T) {
	requirePython3(t)
	ok, reason := (Coder{}).Validate(CodeCapability{Name: "x", Description: "d", Source: "def (: nope"})
	if ok || !strings.Contains(reason, "does not parse") {
		t.Errorf("a syntax error should be rejected, got ok=%v reason=%q", ok, reason)
	}
}

func TestValidateRejectsDynamicExecution(t *testing.T) {
	requirePython3(t)
	for _, source := range []string{"exec('import os')", "eval('1+1')", "__import__('os').system('ls')"} {
		if ok, _ := (Coder{}).Validate(CodeCapability{Name: "x", Description: "d", Source: source}); ok {
			t.Errorf("dynamic execution should be rejected: %s", source)
		}
	}
}

func TestValidateRejectsEmpty(t *testing.T) {
	if ok, _ := (Coder{}).Validate(CodeCapability{Name: "x", Description: "d", Source: "   "}); ok {
		t.Error("empty code should be rejected")
	}
}

// -- install: gated, out-of-process, rolled back on failure ------------------

func TestInstallBindsACapabilityThatRunsOutOfProcess(t *testing.T) {
	requirePython3(t)
	rt := codableRuntime(t)

	note, err := (Coder{}).Install(context.Background(), rt, squareCapability(), nil)
	if err != nil || !strings.Contains(note, "promoted") {
		t.Fatalf("install should promote: note=%q err=%v", note, err)
	}

	tool, ok := rt.ToolBinder.Get("square")
	if !ok {
		t.Fatal("the capability should be bound as a tool")
	}
	// The bound handler shells to the sandboxed script -- the authored code runs
	// as a subprocess, never in this process.
	out, err := tool.Handler(map[string]any{"n": 7})
	if err != nil || !strings.Contains(out, `"square": 49`) {
		t.Errorf("the sandboxed capability should compute 49: out=%q err=%v", out, err)
	}
}

func TestInstallRequiresASandbox(t *testing.T) {
	requirePython3(t)
	rt := NewRuntime("C") // no sandbox
	policy := NewEvolutionPolicy()
	policy.AllowedChanges = []string{"code_capability"}
	rt.EnableEvolution(policy)

	_, err := (Coder{}).Install(context.Background(), rt, squareCapability(), nil)
	if err == nil || !strings.Contains(err.Error(), "requires a Sandbox") {
		t.Fatalf("install without a sandbox should be refused, got %v", err)
	}
}

func TestInstallRefusesAnUnallowedKind(t *testing.T) {
	requirePython3(t)
	rt := codableRuntime(t)
	policy := NewEvolutionPolicy()
	policy.AllowedChanges = []string{} // code_capability not allowed
	rt.EnableEvolution(policy)

	_, err := (Coder{}).Install(context.Background(), rt, squareCapability(), nil)
	var denied *EvolutionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("an unallowed kind should be denied, got %T (%v)", err, err)
	}
}

func TestAFailedTrialRollsBackAndDoesNotBind(t *testing.T) {
	requirePython3(t)
	rt := codableRuntime(t)
	broken := CodeCapability{
		Name:        "broken",
		Description: "d",
		Source:      "import sys, json\nprint(json.dumps({'oops': 1}))\n",
		SampleInput: "{}",
		Expected:    `"square"`, // never present -> trial fails
		Explanation: "will fail its trial",
	}
	_, err := (Coder{}).Install(context.Background(), rt, broken, nil)
	var denied *EvolutionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("a failed trial should deny, got %T (%v)", err, err)
	}
	if _, ok := rt.ToolBinder.Get("broken"); ok {
		t.Error("a rolled-back capability must not stay bound")
	}
	if rt.Sandbox.(*Sandbox).Exists(broken.Relpath()) {
		t.Error("a rolled-back capability must be removed from disk too")
	}
}

func TestInstallRefusesInvalidCodeBeforeTheGate(t *testing.T) {
	requirePython3(t)
	rt := codableRuntime(t)
	_, err := NewCoder().Install(context.Background(), rt, CodeCapability{Name: "x", Description: "d", Source: "def (: bad"}, nil)
	var denied *EvolutionDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("invalid code should be denied before the gate, got %T (%v)", err, err)
	}
}

func TestTrialRunsInTheSandboxAndReportsPass(t *testing.T) {
	requirePython3(t)
	rt := codableRuntime(t)
	trial, err := (Coder{}).Trial(rt, squareCapability())
	if err != nil || !trial.Passed {
		t.Fatalf("a correct capability should pass its trial: %+v err=%v", trial, err)
	}
	if !hasRecord(rt, "coder", "trial PASSED") {
		t.Error("the trial should be recorded on the coder stage")
	}
}

// -- beyond-suspicion review: fail-closed, model-judged ----------------------

func TestReviewIsFailClosedOffline(t *testing.T) {
	rt := NewRuntime("C") // no reviewer bound
	verdict := (Coder{}).Review(context.Background(), rt, squareCapability())
	if verdict.Reasonable || !strings.Contains(verdict.Suspicion, "no reviewer") {
		t.Errorf("offline review must be fail-closed, got %+v", verdict)
	}
}

func TestDefaultInstallRefusesWithoutAReviewer(t *testing.T) {
	requirePython3(t)
	rt := codableRuntime(t) // no LM
	_, err := NewCoder().Install(context.Background(), rt, squareCapability(), nil)
	if err == nil || !strings.Contains(err.Error(), "review") {
		t.Fatalf("the default Coder should refuse without a reviewer, got %v", err)
	}
	if _, ok := rt.ToolBinder.Get("square"); ok {
		t.Error("nothing should be bound when the review refuses")
	}
}

func TestReviewClearsWhenTheModelApproves(t *testing.T) {
	rt := NewRuntime("C")
	rt.LM = &ScriptedLM{Replies: []string{Reply("reasonable", "yes", "suspicion", "none", "rationale", "safe, stdlib only")}}
	verdict := NewCoder().Review(context.Background(), rt, squareCapability())
	if !verdict.Reasonable {
		t.Errorf("an approving model should clear the review, got %+v", verdict)
	}
	if !hasRecord(rt, "code_review", "CLEARED") {
		t.Error("the clearance should be recorded on the code_review stage")
	}
}

func TestReviewWithholdsWhenTheModelIsSuspicious(t *testing.T) {
	rt := NewRuntime("C")
	rt.LM = &ScriptedLM{Replies: []string{Reply("reasonable", "no", "suspicion", "opens a socket", "rationale", "tries to reach the network")}}
	verdict := NewCoder().Review(context.Background(), rt, squareCapability())
	if verdict.Reasonable {
		t.Errorf("a suspicious model should withhold approval, got %+v", verdict)
	}
	if !strings.Contains(verdict.Suspicion, "socket") {
		t.Errorf("the suspicion should be surfaced, got %q", verdict.Suspicion)
	}
}

// -- authoring is judgment ---------------------------------------------------

func TestOfflineAuthoringRefuses(t *testing.T) {
	rt := NewRuntime("C") // no model
	capability, err := (Coder{}).Author(context.Background(), rt, "compute a moving average")
	if capability != nil || err != nil {
		t.Errorf("offline authoring must refuse rather than fabricate, got cap=%v err=%v", capability, err)
	}
	if !hasRecord(rt, "coder", "REFUSED to author") {
		t.Error("the refusal should be recorded on the coder stage")
	}
}

func TestModelAuthorsACapabilityFromItsOutput(t *testing.T) {
	rt := NewRuntime("C")
	rt.LM = &ScriptedLM{Replies: []string{Reply(
		"name", "sum_numbers",
		"description", "sum a list of numbers",
		"code", squareSource,
		"sample_input", `{"numbers": [1, 2, 3]}`,
		"expected", `"total": 6`,
	)}}
	capability, err := (Coder{}).Author(context.Background(), rt, "sum the numbers in a list")
	if err != nil || capability == nil {
		t.Fatalf("a bound model should author a capability: %v", err)
	}
	if capability.Name != "sum_numbers" || capability.Expected != `"total": 6` {
		t.Errorf("the capability should be built from the model's output, got %+v", capability)
	}
	if !strings.Contains(capability.Explanation, "sum the numbers") {
		t.Errorf("the explanation should record the spec, got %q", capability.Explanation)
	}
}
