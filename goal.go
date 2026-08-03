package ear

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Goal -- a session goal: one completion condition that drives the runtime
// forward, cycle after cycle, until it is met, genuinely blocked, or the budget
// is spent.
//
// This is the autonomous-continuation loop a heavyweight harness gives you,
// built the EAR way -- the model judges, code enforces, everything records. A
// Goal is a plain-English completion condition ("finish the analysis and state a
// recommendation"). GoalKeeper.Pursue runs the first cycle, then after each
// cycle asks the model, through JudgeGoalProgress, one question: is the goal
// met -- and if not, *why not*, as exactly one **typed blocker**:
//
//	goal_not_met_yet   more work would help -> continue autonomously
//	needs_user_input   a human must supply something -> stop, surface it
//	external_wait      waiting on an outside event/system -> stop, surface it
//	missing_evidence   the work cannot be verified -> stop, surface it
//	run_failed         it went wrong and cannot recover -> stop, surface it
//
// Only goal_not_met_yet earns a continuation: the keeper derives the next step
// from the evaluator's own next_step and drives another cycle. The loop is
// bounded in code -- a maximum number of continuations (default 8) and a
// no-progress breaker that stops after the same non-progress verdict repeats
// (default 2 times), so an autonomous loop can never run away. A governance stop
// maps to a blocker without special-casing: an approval gate is
// needs_user_input; any other governance refusal is run_failed.
//
// Every evaluation lands on the trail (stage `goal`) with its blocker and
// evidence. With no model bound the goal cannot be judged, so the keeper stops
// at ungraded after the first cycle and never fabricates satisfaction or a
// continuation -- a judgment nobody made is never written down as one.

// The blocker taxonomy. Only GoalNotMet continues the loop; the rest are
// terminal and surface their reason. Satisfied and Ungraded are the keeper's own
// outcomes, not model-named blockers.
const (
	GoalNotMet       = "goal_not_met_yet"
	GoalNeedsInput   = "needs_user_input"
	GoalExternalWait = "external_wait"
	GoalMissingEvid  = "missing_evidence"
	GoalRunFailed    = "run_failed"
	GoalSatisfied    = "satisfied"
	GoalUngraded     = "ungraded"
)

var goalStopBlockers = map[string]bool{GoalNeedsInput: true, GoalExternalWait: true, GoalMissingEvid: true, GoalRunFailed: true}
var goalKnownBlockers = []string{GoalNotMet, GoalNeedsInput, GoalExternalWait, GoalMissingEvid, GoalRunFailed}

// DefaultMaxContinuations bounds an autonomous pursuit's continuations.
const DefaultMaxContinuations = 8

// DefaultNoProgressCap stops a pursuit after this many identical non-progress
// verdicts in a row.
const DefaultNoProgressCap = 2

// Goal is one session goal: a completion condition in plain English, and how
// many autonomous continuations it may drive before the keeper gives up.
type Goal struct {
	Condition        string
	MaxContinuations int
	Active           bool
}

// NewGoal builds a Goal with the default continuation budget, active.
func NewGoal(condition string) Goal {
	return Goal{Condition: condition, MaxContinuations: DefaultMaxContinuations, Active: true}
}

func (g Goal) maxContinuations() int {
	if g.MaxContinuations <= 0 {
		return DefaultMaxContinuations
	}
	return g.MaxContinuations
}

// GoalFromMarkdown reads a goal from a markdown document: a `## Goal` section's
// prose if present, otherwise the whole document (minus headings) as the
// condition.
func GoalFromMarkdown(text string) Goal {
	for _, section := range ParseDocument(text).Sections {
		if strings.Contains(Normalize(section.Name), "goal") {
			if prose := strings.TrimSpace(section.StructuredBody().Prose); prose != "" {
				return NewGoal(prose)
			}
		}
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	condition := strings.TrimSpace(strings.Join(lines, "\n"))
	if condition == "" {
		condition = strings.TrimSpace(text)
	}
	return NewGoal(condition)
}

// GoalEvaluation is one judgment of the goal after a cycle: met or not, the
// single typed blocker if not, the visible evidence, and the next step to try.
type GoalEvaluation struct {
	Satisfied bool
	Blocker   string
	Evidence  string
	NextStep  string
}

// GoalOutcome is where the pursuit ended: satisfied, blocked (a terminal
// blocker), exhausted (a cap tripped), or ungraded (no model). Carries the final
// decision, the deciding evidence, and every evaluation made.
type GoalOutcome struct {
	Goal          string
	Status        string // "satisfied" | "blocked" | "exhausted" | "ungraded"
	Blocker       string
	Decision      string
	Evidence      string
	Continuations int
	History       []GoalEvaluation
}

// Satisfied reports an outright satisfied outcome.
func (o GoalOutcome) Satisfied() bool { return o.Status == "satisfied" }

// GoalKeeper pursues a Goal to a terminal outcome, bounded in code and judged by
// the model.
type GoalKeeper struct {
	// NoProgressCap stops a pursuit after this many identical non-progress
	// verdicts in a row. Zero uses DefaultNoProgressCap.
	NoProgressCap int
}

func (k GoalKeeper) noProgressCap() int {
	if k.NoProgressCap <= 0 {
		return DefaultNoProgressCap
	}
	return k.NoProgressCap
}

// Pursue drives goal against intent until it is satisfied, genuinely blocked, or
// the budget is spent. A genuine fault (not a governance stop) propagates as an
// error, exactly like a bare Runtime.Reason call would.
func (k GoalKeeper) Pursue(rt *Runtime, goal Goal, intent Intent) (GoalOutcome, error) {
	if goal.MaxContinuations <= 0 {
		goal.MaxContinuations = DefaultMaxContinuations
	}
	decision, blocker, evidence, err := k.drive(rt, intent)
	if err != nil {
		return GoalOutcome{}, err
	}
	if blocker != "" {
		return k.blocked(rt, goal, decision, blocker, evidence, 0, nil), nil
	}

	var history []GoalEvaluation
	continuations := 0
	repeats := 0
	lastSignature := ""
	haveSignature := false

	for {
		evaluation := k.evaluate(rt, goal, decision)
		k.record(rt, goal, evaluation, continuations)
		history = append(history, evaluation)

		switch {
		case evaluation.Blocker == GoalUngraded:
			return GoalOutcome{Goal: goal.Condition, Status: "ungraded", Blocker: GoalUngraded,
				Decision: decision, Evidence: evaluation.Evidence, Continuations: continuations, History: history}, nil
		case evaluation.Satisfied:
			goal.Active = false
			return GoalOutcome{Goal: goal.Condition, Status: "satisfied", Blocker: GoalSatisfied,
				Decision: decision, Evidence: evaluation.Evidence, Continuations: continuations, History: history}, nil
		case goalStopBlockers[evaluation.Blocker]:
			return GoalOutcome{Goal: goal.Condition, Status: "blocked", Blocker: evaluation.Blocker,
				Decision: decision, Evidence: evaluation.Evidence, Continuations: continuations, History: history}, nil
		}

		// goal_not_met_yet: continue, if the budget and progress allow.
		signature := Normalize(evaluation.Evidence + " | " + evaluation.NextStep)
		if haveSignature && signature == lastSignature {
			repeats++
		} else {
			repeats = 0
		}
		lastSignature, haveSignature = signature, true
		if repeats >= k.noProgressCap() {
			return k.exhausted(goal, "no_progress", decision, evaluation, continuations, history), nil
		}
		if continuations >= goal.maxContinuations() {
			return k.exhausted(goal, "max_continuations", decision, evaluation, continuations, history), nil
		}

		continuations++
		followUpText := strings.TrimSpace(evaluation.NextStep)
		if followUpText == "" {
			followUpText = goal.Condition
		}
		followUp := Intent{Text: followUpText, Context: copyContext(intent.Context)}
		decision, blocker, evidence, err = k.drive(rt, followUp)
		if err != nil {
			return GoalOutcome{}, err
		}
		if blocker != "" {
			return k.blocked(rt, goal, decision, blocker, evidence, continuations, history), nil
		}
	}
}

// -- driving a cycle ----------------------------------------------------------

// drive runs one cycle. A governance stop is not an error to propagate -- it is
// a typed blocker: an approval gate is needs_user_input, any other governance
// refusal is run_failed. A genuine fault is returned as an error.
func (GoalKeeper) drive(rt *Runtime, intent Intent) (decision, blocker, evidence string, err error) {
	result, reasonErr := rt.Reason(context.Background(), intent, nil)
	if reasonErr == nil {
		return fmtSprintAny(result), "", "", nil
	}
	var parked *ApprovalRequiredError
	if errors.As(reasonErr, &parked) {
		return "", GoalNeedsInput, reasonErr.Error(), nil
	}
	if isBlockingError(reasonErr) {
		return "", GoalRunFailed, reasonErr.Error(), nil
	}
	return "", "", "", reasonErr
}

// -- judging the goal ----------------------------------------------------------

func (k GoalKeeper) evaluate(rt *Runtime, goal Goal, decision string) GoalEvaluation {
	if rt.LM == nil {
		return GoalEvaluation{Satisfied: false, Blocker: GoalUngraded,
			Evidence: "no model bound -- a goal is a judgment, and none was made"}
	}
	out, err := JudgeGoalProgress.Run(context.Background(), rt.LM, GoalProgressIn{
		Goal: goal.Condition, Progress: goalProgress(rt, decision),
	})
	if err != nil {
		return GoalEvaluation{Satisfied: false, Blocker: GoalUngraded, Evidence: "goal judgment failed: " + err.Error()}
	}
	blocker := GoalSatisfied
	if !out.Satisfied {
		blocker = readGoalBlocker(out.Blocker)
	}
	return GoalEvaluation{
		Satisfied: out.Satisfied,
		Blocker:   blocker,
		Evidence:  strings.TrimSpace(out.Evidence),
		NextStep:  strings.TrimSpace(out.NextStep),
	}
}

// goalProgress is what the evaluator sees: the latest decision, plus the
// runtime's recent remembered context so it judges the whole thread, not one
// turn in isolation.
func goalProgress(rt *Runtime, decision string) string {
	parts := []string{"Most recent outcome:\n" + decision}
	if rt.Memory != nil && rt.Memory.Len() > 0 {
		if window := rt.Memory.ContextWindow(); window != "" {
			parts = append(parts, "Recent history:\n"+window)
		}
	}
	return strings.Join(parts, "\n\n")
}

// -- terminal outcomes ---------------------------------------------------------

func (k GoalKeeper) blocked(rt *Runtime, goal Goal, decision, blocker, evidence string, continuations int, history []GoalEvaluation) GoalOutcome {
	evaluation := GoalEvaluation{Satisfied: false, Blocker: blocker, Evidence: evidence}
	k.record(rt, goal, evaluation, continuations)
	history = append(append([]GoalEvaluation{}, history...), evaluation)
	return GoalOutcome{Goal: goal.Condition, Status: "blocked", Blocker: blocker,
		Decision: decision, Evidence: evidence, Continuations: continuations, History: history}
}

func (GoalKeeper) exhausted(goal Goal, reason, decision string, evaluation GoalEvaluation, continuations int, history []GoalEvaluation) GoalOutcome {
	return GoalOutcome{Goal: goal.Condition, Status: "exhausted", Blocker: reason,
		Decision: decision, Evidence: evaluation.Evidence, Continuations: continuations, History: history}
}

func (GoalKeeper) record(rt *Runtime, goal Goal, evaluation GoalEvaluation, continuation int) {
	if rt == nil || rt.ReasoningLog == nil {
		return
	}
	output := evaluation.Blocker
	if evaluation.Satisfied {
		output = GoalSatisfied
	}
	model := ""
	if evaluation.Blocker != GoalUngraded && rt.LM != nil {
		model = "llm"
	}
	rt.ReasoningLog.Record(Record{
		Stage:     "goal",
		Inputs:    map[string]any{"goal": goal.Condition, "continuation": continuation, "next_step": evaluation.NextStep},
		Output:    output,
		Rationale: evaluation.Evidence,
		Model:     model,
	})
}

// readGoalBlocker maps the model's blocker word onto the taxonomy. An
// unrecognized but not-satisfied answer defaults to goal_not_met_yet -- the only
// reading that keeps the loop honest without inventing a stop the model did not
// name.
func readGoalBlocker(value string) string {
	key := strings.ReplaceAll(Normalize(value), " ", "_")
	for _, blocker := range goalKnownBlockers {
		if strings.Contains(blocker, key) || strings.Contains(key, blocker) {
			return blocker
		}
	}
	return GoalNotMet
}

// fmtSprintAny renders a decision value as text, treating a nil result as "".
func fmtSprintAny(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
