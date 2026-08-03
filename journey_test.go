package ear

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func journeyRuntime(steps ...string) *Runtime {
	if len(steps) == 0 {
		steps = []string{"Band the profile.", "Grade the risk.", "Decide."}
	}
	guru := &Persona{Name: "Guru"}
	w := &Workflow{Name: "Underwriting Workflow"}
	for _, s := range steps {
		w.AddStep(s, guru)
	}
	p := &Process{Name: "Underwriting", Description: "Underwrite a loan."}
	p.AddWorkflow(w)
	rt := NewRuntime("Journey Runtime")
	rt.AddProcess(p)
	return rt
}

func journeyPath(t *testing.T) string { return filepath.Join(t.TempDir(), "j.md") }

func journeyStages(rt *Runtime, stage string) int {
	n := 0
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == stage {
			n++
		}
	}
	return n
}

func TestJourneyWalksAllLegsToCompletion(t *testing.T) {
	rt := journeyRuntime()
	path := journeyPath(t)
	j := NewJourney(path)
	intent := NewIntent("Underwrite a loan", map[string]any{"loan_amount": 20000.0})

	status, err := j.Run(rt, &intent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if status != journeyCompleted || len(j.Legs) != 3 || j.Decision() == "" {
		t.Fatalf("a three-step journey should complete: status=%q legs=%d", status, len(j.Legs))
	}
	// The record is durable and carries every leg.
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "Status: completed") || !strings.Contains(string(data), "## Leg 3") {
		t.Errorf("the record should be complete:\n%s", data)
	}
}

func TestJourneyResumeReplaysNothing(t *testing.T) {
	rt := journeyRuntime()
	path := journeyPath(t)
	intent := NewIntent("Underwrite a loan", nil)
	if _, err := NewJourney(path).Run(rt, &intent, nil); err != nil {
		t.Fatal(err)
	}
	// A settled journey run again replays nothing.
	j := NewJourney(path)
	status, err := j.Run(rt, nil, nil)
	if err != nil || status != journeyCompleted || len(j.Legs) != 3 {
		t.Errorf("a completed journey should replay nothing: status=%q legs=%d err=%v", status, len(j.Legs), err)
	}
}

func TestJourneyParksOnApprovalGateThenResumes(t *testing.T) {
	rt := journeyRuntime("Approve the disbursement.")
	rt.AddPolicy(&Policy{Name: "Disbursement Gate", FallbackExpression: "false", ApprovalRequired: true})
	path := journeyPath(t)
	intent := NewIntent("Disburse the loan", nil)

	status, err := NewJourney(path).Run(rt, &intent, nil)
	if err != nil || status != journeyPending {
		t.Fatalf("an approval gate should park the journey: status=%q err=%v", status, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "Parked:") || !strings.Contains(string(data), "Awaiting: Disbursement Gate") {
		t.Errorf("a parked journey should stamp when and what it awaits:\n%s", data)
	}

	// Resume with a human's verdict releases the gate.
	verdict := true
	status, err = NewJourney(path).Run(rt, nil, &ApprovalVerdict{Verdict: &verdict, Approver: "boss"})
	if err != nil || status != journeyCompleted {
		t.Fatalf("an approved journey should complete: status=%q err=%v", status, err)
	}
}

func TestJourneyBlocksOnAViolatedPolicy(t *testing.T) {
	rt := journeyRuntime("Wire the funds.")
	rt.AddPolicy(&Policy{Name: "Hard Cap", FallbackExpression: "false"}) // violated, not gated -> hard block
	path := journeyPath(t)
	intent := NewIntent("Wire funds", nil)

	status, err := NewJourney(path).Run(rt, &intent, nil)
	if err != nil || status != journeyBlocked {
		t.Fatalf("a hard policy block should end the journey BLOCKED: status=%q err=%v", status, err)
	}
}

func TestJourneyRefusesToResumeOverAChangedStack(t *testing.T) {
	path := journeyPath(t)
	intent := NewIntent("Underwrite", nil)
	if _, err := NewJourney(path).Run(journeyRuntime("Step one.", "Step two."), &intent, nil); err != nil {
		t.Fatal(err)
	}
	// The stack now authors a different first step.
	changed := journeyRuntime("A completely different step.", "Step two.")
	_, err := NewJourney(path).Run(changed, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "forge the record") {
		t.Errorf("resuming over a changed plan should be refused, got %v", err)
	}
}

func TestJourneyRoutingConcludesEarly(t *testing.T) {
	rt := journeyRuntime("First step.", "Second step.", "Third step.")
	rt.Processes[0].Workflows[0].Routes = "After the first step, if the profile is thin, conclude."
	// A bound model lights up reasoning too; a Default that reads as 'conclude'
	// for RouteAfterLeg (and is harmless to other signatures) ends after leg 1.
	rt.LM = &ScriptedLM{Default: Reply("next_step", "conclude", "rationale", "thin profile")}
	path := journeyPath(t)
	intent := NewIntent("Underwrite", nil)

	status, err := NewJourney(path).Run(rt, &intent, nil)
	if err != nil {
		t.Fatal(err)
	}
	if status != journeyCompleted {
		t.Fatalf("routing to conclude should complete, got %q", status)
	}
	j := NewJourney(path)
	_ = j.load()
	if len(j.Legs) != 1 {
		t.Errorf("routing should have concluded after one leg, walked %d", len(j.Legs))
	}
	if journeyStages(rt, "routing") == 0 {
		t.Error("a routed leg should leave a routing record")
	}
}

// erroringReasoner always faults, to exercise the retry path.
type erroringReasoner struct{ calls int }

func (e *erroringReasoner) Reason(_ context.Context, _ *Runtime, _ Intent, _ []*Workflow, _ *Research) (any, error) {
	e.calls++
	return nil, errors.New("transient boom")
}

func TestJourneyRetriesAFaultingLegThenFails(t *testing.T) {
	rt := journeyRuntime("Flaky step.")
	budget := 2
	rt.Processes[0].Workflows[0].RetryBudget = &budget
	reasoner := &erroringReasoner{}
	rt.Reasoner = reasoner
	path := journeyPath(t)
	intent := NewIntent("do it", nil)

	status, err := NewJourney(path).Run(rt, &intent, nil)
	if err != nil || status != journeyFailed {
		t.Fatalf("an exhausted retry budget should fail the journey: status=%q err=%v", status, err)
	}
	if reasoner.calls != 3 { // 1 + budget of 2
		t.Errorf("the leg should be attempted 1+budget times, got %d", reasoner.calls)
	}
	if journeyStages(rt, "retry") == 0 {
		t.Error("each retry should leave a record")
	}
}

func TestJourneysRunnerEscalatesAnExpiredPark(t *testing.T) {
	dir := t.TempDir()
	rt := journeyRuntime("Approve it.")
	days := 3.0
	rt.AddPolicy(&Policy{Name: "Slow Gate", ApprovalRequired: true, EscalationDays: &days, Escalation: "after 3 days"})

	// A journey parked long ago, awaiting the escalating policy.
	parked := time.Now().Add(-10 * 24 * time.Hour).UTC().Format(parkedTimeFormat)
	record := "# Journey -- Approve it\n\nStatus: PENDING APPROVAL\nLegs walked: 0\nParked: " + parked +
		"\nAwaiting: Slow Gate\n\n## Intent\n\n> Approve it\n"
	path := filepath.Join(dir, "j.md")
	if err := os.WriteFile(path, []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}

	outcomes, err := (Journeys{}).RunAll(rt, dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if outcomes["j.md"] != journeyEscalated {
		t.Fatalf("a park past its deadline should escalate, got %q", outcomes["j.md"])
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "## Escalation") || !strings.Contains(string(data), "deadline has passed") {
		t.Errorf("the escalation should be recorded in the journey file:\n%s", data)
	}
}

func TestJourneyConsumesAnEventIntoContext(t *testing.T) {
	rt := journeyRuntime("Only step.")
	dir := t.TempDir()
	path := filepath.Join(dir, "j.md")
	// An event dropped before the first run folds in at the start of the walk.
	events := filepath.Join(dir, "events")
	if err := os.MkdirAll(events, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(events, "j-signal.md"), []byte("# Signal\n\n## Context\n\n- rate: 6.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	j := NewJourney(path)
	intent := NewIntent("Underwrite", nil)
	if _, err := j.Run(rt, &intent, nil); err != nil {
		t.Fatal(err)
	}
	if !containsStr(j.EventsConsumed, "j-signal.md") {
		t.Errorf("the event should be consumed once, got %v", j.EventsConsumed)
	}
	if j.Context["rate"] == nil {
		t.Errorf("the event's facts should merge into context, got %v", j.Context)
	}
	if journeyStages(rt, "event") == 0 {
		t.Error("consuming an event should leave a record")
	}
}
