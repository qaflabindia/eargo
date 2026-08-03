package ear

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Adversary -- the ATC adversarial-deliberation hook.
//
// On the intent path, a *flagged* intent takes an adversarial pass before it
// executes: ATC argues the strongest case against the action, argues the
// defense, and returns a verdict -- uphold, escalate, or overturn. It is
// deliberation *when triggered*, not on every cycle: most intents are not
// flagged, and an unflagged intent is never delayed.
//
//   - IsFlagged is the trigger: an intent is flagged when its context declares
//     high stakes or an explicit adversarial request, or when its acting agent
//     is on probation in the AECC registry (EnvelopeRegistry). It returns *why*.
//   - AdversarialReview is the pass: with a model bound it runs the native
//     AdversarialChallenge judgment; offline it degrades to a deterministic,
//     conservative fallback -- a flagged action with low confidence or high
//     stakes escalates rather than being silently upheld. Either way challenge,
//     defense and verdict land on the runtime's one audit spine.
//
// The review never *executes* anything: it returns a verdict a caller (an
// operator, the governance plane) acts on.

// Verdicts an adversarial review returns.
const (
	VerdictUphold   = "uphold"
	VerdictEscalate = "escalate"
	VerdictOverturn = "overturn"
)

var adversarialVerdicts = map[string]bool{VerdictUphold: true, VerdictEscalate: true, VerdictOverturn: true}

// Context keys that ask for, or raise the stakes warranting, an adversarial pass.
var (
	stakesKeys     = []string{"high_stakes", "adversarial", "adversarial_review", "irreversible", "flagged"}
	confidenceKeys = []string{"confidence", "production_confidence", "certainty"}
)

// stakesTruthy coerces a context value to a stakes-raising boolean.
func stakesTruthy(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		return v > 0
	case int:
		return v > 0
	case int64:
		return v > 0
	}
	switch Normalize(fmt.Sprint(value)) {
	case "true", "yes", "y", "1", "high", "critical":
		return true
	}
	return false
}

// deterministicFloor is the factual signals that flag an intent regardless of
// any judgment: an explicit high-stakes/irreversible/adversarial context value,
// or an acting agent AECC has placed on probation. Facts, not opinions.
func deterministicFloor(intent Intent, registry *EnvelopeRegistry) (bool, string) {
	for _, key := range stakesKeys {
		if v, ok := intent.Context[key]; ok && stakesTruthy(v) {
			return true, "context flags '" + key + "'"
		}
	}
	if registry != nil {
		if agent := firstString(intent.Context, actorKeys); agent != "" {
			if envelope := registry.Get(agent); envelope != nil && Normalize(envelope.Status) == EnvelopeProbation {
				return true, "acting agent '" + agent + "' is on probation"
			}
		}
	}
	return false, ""
}

// IsFlagged reports whether intent warrants an adversarial pass, and why. A
// factual floor always flags (an explicit high-stakes value or a probationary
// acting agent); otherwise, with a model bound, FlagForAdversarialReview judges
// it; offline, an unremarkable intent is not flagged, and says so.
func IsFlagged(intent Intent, registry *EnvelopeRegistry, lm LM) (bool, string) {
	if floored, reason := deterministicFloor(intent, registry); floored {
		return true, reason
	}
	if lm != nil {
		out, err := FlagForAdversarialReview.Run(context.Background(), lm, FlagIntentIn{
			IntentText: intent.Text,
			Context:    intent.Context,
		})
		if err != nil {
			return false, "flag judgment failed: " + err.Error()
		}
		reason := out.Reason
		if reason == "" {
			if out.Flag {
				reason = "model flagged for review"
			} else {
				reason = "model saw no need for review"
			}
		}
		return out.Flag, reason
	}
	return false, "no high-stakes signal and no model to judge -- not flagged"
}

// ReviewOutcome is the result of an adversarial pass: the verdict, the two sides
// argued, and why it was reviewed. Passed is true only on an outright uphold --
// an escalate or overturn stops the action pending a human or a rethink.
type ReviewOutcome struct {
	Verdict   string
	Concern   string
	Challenge string
	Defense   string
	Rationale string
}

// Passed reports an outright uphold.
func (o ReviewOutcome) Passed() bool { return o.Verdict == VerdictUphold }

// Escalated reports a verdict that a human must decide.
func (o ReviewOutcome) Escalated() bool { return o.Verdict == VerdictEscalate }

// AdversarialReview is ATC's adversarial pass over a flagged intent. LLM-judged
// when a model is bound (the AdversarialChallenge signature), deterministic and
// conservative offline.
type AdversarialReview struct {
	// Threshold is the confidence at or above which the offline fallback upholds
	// a flagged action. Zero uses 0.6.
	Threshold float64
}

func (r AdversarialReview) threshold() float64 {
	if r.Threshold <= 0 {
		return 0.6
	}
	return r.Threshold
}

// Review runs the adversarial pass over intent and records challenge, defense
// and verdict on the audit spine.
func (r AdversarialReview) Review(rt *Runtime, intent Intent, decision any, concern string) ReviewOutcome {
	var outcome ReviewOutcome
	if rt.LM != nil {
		outcome = r.judge(rt.LM, intent, decision, concern)
	} else {
		outcome = r.fallback(intent, concern)
	}
	if rt.ReasoningLog != nil {
		model := ""
		if rt.LM != nil {
			model = "llm"
		}
		rt.ReasoningLog.Record(Record{
			Stage:     "adversarial",
			Inputs:    map[string]any{"intent": intent.Text, "context": intent.Context, "concern": concern},
			Output:    strings.ToUpper(outcome.Verdict) + " -- " + outcome.Rationale,
			Rationale: "challenge: " + outcome.Challenge + " | defense: " + outcome.Defense,
			Model:     model,
		})
	}
	return outcome
}

// ReviewFlagged reviews intent only if it is flagged; otherwise it returns nil so
// the caller proceeds without a pass. The flag decision itself is recorded, so a
// decision *not* to review is on the record too, never a silent skip.
func (r AdversarialReview) ReviewFlagged(rt *Runtime, intent Intent, decision any, registry *EnvelopeRegistry) *ReviewOutcome {
	flagged, concern := IsFlagged(intent, registry, rt.LM)
	if rt.ReasoningLog != nil {
		output := "not flagged"
		if flagged {
			output = "flagged for adversarial review"
		}
		rt.ReasoningLog.Record(Record{
			Stage:     "flag",
			Inputs:    map[string]any{"intent": intent.Text, "context": intent.Context},
			Output:    output,
			Rationale: concern,
		})
	}
	if !flagged {
		return nil
	}
	outcome := r.Review(rt, intent, decision, concern)
	return &outcome
}

// -- the two paths -----------------------------------------------------------

func (r AdversarialReview) judge(lm LM, intent Intent, decision any, concern string) ReviewOutcome {
	if concern == "" {
		concern = "flagged for adversarial review"
	}
	decisionText := "none reached yet"
	if decision != nil {
		decisionText = fmt.Sprint(decision)
	}
	out, err := AdversarialChallenge.Run(context.Background(), lm, AdversarialChallengeIn{
		IntentText: intent.Text,
		Context:    intent.Context,
		Concern:    concern,
		Decision:   decisionText,
	})
	if err != nil {
		return ReviewOutcome{Verdict: VerdictEscalate, Concern: concern,
			Rationale: "adversarial pass could not conclude: " + err.Error()}
	}
	verdict := ""
	if fields := strings.Fields(Normalize(out.Verdict)); len(fields) > 0 {
		verdict = fields[0]
	}
	if !adversarialVerdicts[verdict] {
		// An unparseable verdict is never guessed into an uphold -- an
		// adversarial pass that cannot conclude escalates to a human.
		verdict = VerdictEscalate
	}
	return ReviewOutcome{
		Verdict:   verdict,
		Concern:   concern,
		Challenge: out.Challenge,
		Defense:   out.Defense,
		Rationale: orDefault(out.Rationale, "adversarial judgment"),
	}
}

// fallback is the offline path: no adversary to argue, so decide conservatively
// from the facts. A flagged action escalates unless its own confidence is high;
// it is never silently upheld, because no judgment was actually made.
func (r AdversarialReview) fallback(intent Intent, concern string) ReviewOutcome {
	confidence, hasConfidence := 0.0, false
	for _, key := range confidenceKeys {
		if v, ok := intent.Context[key]; ok {
			if f, ok := toFloat(v); ok {
				confidence, hasConfidence = f, true
			}
			break
		}
	}
	if hasConfidence && confidence >= r.threshold() {
		return ReviewOutcome{
			Verdict: VerdictUphold, Concern: concern,
			Rationale: "offline fallback: flagged action carries confidence " +
				strconv.FormatFloat(confidence, 'g', -1, 64) + " >= " +
				strconv.FormatFloat(r.threshold(), 'g', -1, 64) + ", upheld deterministically",
		}
	}
	return ReviewOutcome{
		Verdict: VerdictEscalate, Concern: concern,
		Rationale: "offline fallback: flagged action lacks sufficient confidence to uphold without an " +
			"adversarial judgment -- escalated to a human",
	}
}

// toFloat reads a context value as a float, when it is one.
func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}
