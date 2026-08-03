package ear

import (
	"strings"
	"testing"
)

func adversarialRecords(rt *Runtime, stage string) []Record {
	var out []Record
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == stage {
			out = append(out, rec)
		}
	}
	return out
}

// -- the trigger -------------------------------------------------------------

func TestIsFlaggedByHighStakesContext(t *testing.T) {
	flagged, why := IsFlagged(NewIntent("wire the funds", map[string]any{"high_stakes": true}), nil, nil)
	if !flagged || !strings.Contains(why, "high_stakes") {
		t.Errorf("an explicit high-stakes context must flag: flagged=%v why=%q", flagged, why)
	}
}

func TestIsFlaggedByProbationaryAgent(t *testing.T) {
	registry := NewEnvelopeRegistry()
	registry.Certify("svc:nightly", []string{"underwrite"}, 2, 0.8, "")
	registry.Probation("svc:nightly", "recent anomaly")

	flagged, why := IsFlagged(NewIntent("underwrite", map[string]any{"agent": "svc:nightly"}), registry, nil)
	if !flagged || !strings.Contains(why, "probation") {
		t.Errorf("a probationary acting agent must flag: flagged=%v why=%q", flagged, why)
	}
}

func TestNotFlaggedOfflineWithoutSignals(t *testing.T) {
	flagged, why := IsFlagged(NewIntent("routine lookup", nil), nil, nil)
	if flagged || !strings.Contains(why, "not flagged") {
		t.Errorf("an unremarkable offline intent must not be flagged: flagged=%v why=%q", flagged, why)
	}
}

func TestIsFlaggedByModelWhenBound(t *testing.T) {
	lm := &ScriptedLM{Replies: []string{Reply("flag", "yes", "reason", "irreversible fund movement")}}
	flagged, why := IsFlagged(NewIntent("move money", nil), nil, lm)
	if !flagged || !strings.Contains(why, "irreversible") {
		t.Errorf("a bound model should judge the flag: flagged=%v why=%q", flagged, why)
	}
}

// -- the offline fallback ----------------------------------------------------

func TestOfflineFallbackEscalatesLowConfidence(t *testing.T) {
	rt := NewRuntime("A")
	outcome := (AdversarialReview{}).Review(rt, NewIntent("risky", map[string]any{"confidence": 0.3}), nil, "flagged")
	if !outcome.Escalated() || outcome.Passed() {
		t.Errorf("a low-confidence flagged action must escalate offline, got %+v", outcome)
	}
}

func TestOfflineFallbackUpholdsHighConfidence(t *testing.T) {
	rt := NewRuntime("A")
	outcome := (AdversarialReview{}).Review(rt, NewIntent("routine", map[string]any{"confidence": 0.9}), nil, "flagged")
	if !outcome.Passed() {
		t.Errorf("a high-confidence flagged action upholds deterministically, got %+v", outcome)
	}
}

// -- the model path ----------------------------------------------------------

func TestModelReviewReturnsVerdictAndRecords(t *testing.T) {
	rt := NewRuntime("A")
	rt.LM = &ScriptedLM{Replies: []string{Reply(
		"challenge", "could be exploited to drain funds",
		"defense", "amount is capped and reversible",
		"verdict", "uphold",
		"rationale", "the defense answers the challenge",
	)}}
	outcome := (AdversarialReview{}).Review(rt, NewIntent("transfer", nil), "Approved", "flagged")
	if !outcome.Passed() || outcome.Challenge == "" || outcome.Defense == "" {
		t.Fatalf("a model uphold should carry both sides: %+v", outcome)
	}
	records := adversarialRecords(rt, "adversarial")
	if len(records) != 1 || !strings.HasPrefix(records[0].Output, "UPHOLD") {
		t.Errorf("the verdict should land on the spine: %+v", records)
	}
}

func TestUnreadableVerdictEscalates(t *testing.T) {
	rt := NewRuntime("A")
	rt.LM = &ScriptedLM{Replies: []string{Reply("verdict", "maybe", "challenge", "x", "defense", "y", "rationale", "unsure")}}
	outcome := (AdversarialReview{}).Review(rt, NewIntent("act", nil), nil, "flagged")
	if !outcome.Escalated() {
		t.Errorf("an unparseable verdict must escalate to a human, got %q", outcome.Verdict)
	}
}

// -- the hook ----------------------------------------------------------------

func TestReviewFlaggedSkipsUnflaggedButRecordsTheDecision(t *testing.T) {
	rt := NewRuntime("A")
	outcome := (AdversarialReview{}).ReviewFlagged(rt, NewIntent("routine lookup", nil), nil, nil)
	if outcome != nil {
		t.Errorf("an unflagged intent should not be reviewed, got %+v", outcome)
	}
	flags := adversarialRecords(rt, "flag")
	if len(flags) != 1 || flags[0].Output != "not flagged" {
		t.Errorf("the not-flagged decision should still be on the record: %+v", flags)
	}
	if len(adversarialRecords(rt, "adversarial")) != 0 {
		t.Error("an unflagged intent must not trigger a review pass")
	}
}

func TestReviewFlaggedReviewsAFlaggedIntent(t *testing.T) {
	rt := NewRuntime("A")
	outcome := (AdversarialReview{}).ReviewFlagged(rt, NewIntent("wire funds", map[string]any{"high_stakes": true, "confidence": 0.2}), nil, nil)
	if outcome == nil || !outcome.Escalated() {
		t.Fatalf("a flagged, low-confidence intent should be reviewed and escalate: %+v", outcome)
	}
	if len(adversarialRecords(rt, "flag")) != 1 || len(adversarialRecords(rt, "adversarial")) != 1 {
		t.Error("both the flag decision and the review should be recorded")
	}
}
