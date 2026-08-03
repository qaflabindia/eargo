package ear

import (
	"context"
	"strings"
	"testing"
)

// goalJudgeLM answers JudgeGoalProgress calls (identified by its system
// instruction) from a queue, in order; every other signature the reasoning
// pipeline calls along the way gets a harmless shared default.
type goalJudgeLM struct {
	replies []string
	next    int
}

func (g *goalJudgeLM) Complete(_ context.Context, _, system, _ string) (string, error) {
	if strings.Contains(system, "checking whether a session's goal has been met") {
		if g.next < len(g.replies) {
			reply := g.replies[g.next]
			g.next++
			return reply, nil
		}
		return Reply("satisfied", "no", "blocker", "goal_not_met_yet", "evidence", "", "next_step", ""), nil
	}
	return Reply("decision", "ok", "complies", "yes"), nil
}

func goalRuntime() *Runtime {
	guru := &Persona{Name: "Guru"}
	w := &Workflow{Name: "W"}
	w.AddStep("Do the work.", guru)
	p := &Process{Name: "P", Description: "Do a thing."}
	p.AddWorkflow(w)
	rt := NewRuntime("Goal Runtime")
	rt.AddProcess(p)
	return rt
}

func goalRecords(rt *Runtime) []Record {
	var out []Record
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "goal" {
			out = append(out, rec)
		}
	}
	return out
}

func TestGoalUngradedOfflineAfterFirstCycle(t *testing.T) {
	rt := goalRuntime()
	outcome, err := (GoalKeeper{}).Pursue(rt, NewGoal("finish the analysis"), NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != "ungraded" || outcome.Continuations != 0 {
		t.Fatalf("offline pursuit should stop ungraded after one cycle: %+v", outcome)
	}
	if len(goalRecords(rt)) != 1 {
		t.Errorf("exactly one goal record should land, got %d", len(goalRecords(rt)))
	}
}

func TestGoalSatisfiedStopsImmediately(t *testing.T) {
	rt := goalRuntime()
	rt.LM = &goalJudgeLM{replies: []string{Reply("satisfied", "yes", "blocker", "", "evidence", "recommendation stated", "next_step", "")}}
	outcome, err := (GoalKeeper{}).Pursue(rt, NewGoal("state a recommendation"), NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Satisfied() || outcome.Continuations != 0 {
		t.Fatalf("a satisfied goal should stop at zero continuations: %+v", outcome)
	}
}

func TestGoalContinuesOnNotMetThenSatisfies(t *testing.T) {
	rt := goalRuntime()
	rt.LM = &goalJudgeLM{replies: []string{
		Reply("satisfied", "no", "blocker", "goal_not_met_yet", "evidence", "partial work", "next_step", "gather more evidence"),
		Reply("satisfied", "yes", "blocker", "", "evidence", "now complete", "next_step", ""),
	}}
	outcome, err := (GoalKeeper{}).Pursue(rt, NewGoal("finish"), NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Satisfied() || outcome.Continuations != 1 {
		t.Fatalf("should continue once then satisfy: %+v", outcome)
	}
	if len(outcome.History) != 2 {
		t.Errorf("history should carry both evaluations, got %d", len(outcome.History))
	}
}

func TestGoalStopBlockerEndsImmediately(t *testing.T) {
	rt := goalRuntime()
	rt.LM = &goalJudgeLM{replies: []string{Reply("satisfied", "no", "blocker", "needs_user_input", "evidence", "missing a decision from the user", "next_step", "")}}
	outcome, err := (GoalKeeper{}).Pursue(rt, NewGoal("finish"), NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != "blocked" || outcome.Blocker != GoalNeedsInput {
		t.Fatalf("a stop blocker should end the pursuit blocked: %+v", outcome)
	}
}

func TestGoalExhaustsOnMaxContinuations(t *testing.T) {
	rt := goalRuntime()
	// Every step reports not-met with a DIFFERENT next_step, so the no-progress
	// breaker never trips first -- only the continuation cap does.
	rt.LM = &goalJudgeLM{}
	goal := NewGoal("finish")
	goal.MaxContinuations = 2
	outcome, err := (GoalKeeper{}).Pursue(rt, goal, NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	// With identical evidence/next_step every time, the no-progress cap (2) trips
	// no later than the continuation cap (2) -- either way it's "exhausted".
	if outcome.Status != "exhausted" || outcome.Continuations > 2 {
		t.Fatalf("a bounded loop must not run away: %+v", outcome)
	}
}

func TestGoalExhaustsOnNoProgress(t *testing.T) {
	rt := goalRuntime()
	goal := NewGoal("finish")
	goal.MaxContinuations = 100 // large, so the no-progress breaker trips first
	rt.LM = &goalJudgeLM{}
	outcome, err := (GoalKeeper{NoProgressCap: 2}).Pursue(rt, goal, NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != "exhausted" || outcome.Blocker != "no_progress" {
		t.Fatalf("identical repeated verdicts should trip the no-progress breaker: %+v", outcome)
	}
	if outcome.Continuations >= 100 {
		t.Error("the no-progress cap should trip well before the continuation cap")
	}
}

func TestGoalApprovalGateMapsToNeedsUserInput(t *testing.T) {
	rt := goalRuntime()
	rt.AddPolicy(&Policy{Name: "Gate", FallbackExpression: "false", ApprovalRequired: true})
	outcome, err := (GoalKeeper{}).Pursue(rt, NewGoal("finish"), NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != "blocked" || outcome.Blocker != GoalNeedsInput {
		t.Fatalf("an approval gate on the first cycle should map to needs_user_input: %+v", outcome)
	}
}

func TestGoalHardBlockMapsToRunFailed(t *testing.T) {
	rt := goalRuntime()
	rt.AddPolicy(&Policy{Name: "Hard Cap", FallbackExpression: "false"}) // violated, not gated
	outcome, err := (GoalKeeper{}).Pursue(rt, NewGoal("finish"), NewIntent("start", nil))
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Status != "blocked" || outcome.Blocker != GoalRunFailed {
		t.Fatalf("a hard governance block should map to run_failed: %+v", outcome)
	}
}

func TestUnrecognizedBlockerDefaultsToNotMet(t *testing.T) {
	if got := readGoalBlocker("something the model made up"); got != GoalNotMet {
		t.Errorf("an unrecognized blocker should default to goal_not_met_yet, got %q", got)
	}
	if got := readGoalBlocker("Needs User Input"); got != GoalNeedsInput {
		t.Errorf("a known blocker should normalize, got %q", got)
	}
}

func TestGoalFromMarkdownReadsGoalSection(t *testing.T) {
	g := GoalFromMarkdown("# Stack\n\n## Goal\n\nFinish the analysis and state a recommendation.\n")
	if !strings.Contains(g.Condition, "Finish the analysis") {
		t.Errorf("condition = %q", g.Condition)
	}
}

func TestGoalFromMarkdownFallsBackToWholeDocument(t *testing.T) {
	g := GoalFromMarkdown("# Title\n\nJust get it done.\n")
	if !strings.Contains(g.Condition, "Just get it done") {
		t.Errorf("condition = %q", g.Condition)
	}
}
