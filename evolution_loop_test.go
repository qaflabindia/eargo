package ear

import (
	"errors"
	"strings"
	"testing"
)

// evolvableForLoop enables evolution with the legitimacy gate as the one that
// judges purpose -- the Evolver's own explanation requirement is relaxed so the
// AAWDFC floor is exercised.
func evolvableForLoop(rt *Runtime) {
	policy := NewEvolutionPolicy()
	policy.AllowedChanges = []string{"skill_prompt"}
	policy.RequireSandbox = false
	policy.RequireEvaluation = false
	policy.RequireExplanation = false
	rt.EnableEvolution(policy)
	rt.LegitimacyGate = LegitimacyGate{}
}

func hasLegitimacyRecord(rt *Runtime, substr string) bool {
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "legitimacy" && strings.Contains(rec.Output, substr) {
			return true
		}
	}
	return false
}

// -- ALCC: adaptations into candidates ---------------------------------------

func TestALCCTurnsAdaptationsIntoCandidates(t *testing.T) {
	rt := NewRuntime("L")
	rt.Adaptations.Impressions = append(rt.Adaptations.Impressions,
		&Adaptation{Name: "a1", Insight: "Decline grade E when DTI exceeds 0.5"},
		&Adaptation{Name: "a2", Insight: "Flag thin-file applicants for review"})

	candidates := LearningLoop{}.Candidates(rt)
	if len(candidates) != 2 {
		t.Fatalf("each insight should become a candidate, got %d", len(candidates))
	}
	for _, c := range candidates {
		if strings.TrimSpace(c.Explanation) == "" {
			t.Error("a candidate must carry its provenance as the required explanation")
		}
	}
	if candidates[0].Payload["origin"] != "alcc" {
		t.Errorf("a candidate should be stamped with its ALCC origin, got %+v", candidates[0].Payload)
	}
}

func TestALCCIgnoresEmptyInsights(t *testing.T) {
	rt := NewRuntime("L")
	rt.Adaptations.Impressions = append(rt.Adaptations.Impressions, &Adaptation{Name: "blank", Insight: "   "})
	if candidates := (LearningLoop{}).Candidates(rt); len(candidates) != 0 {
		t.Errorf("an empty insight should yield no candidate, got %d", len(candidates))
	}
}

// -- AAWDFC: legitimacy ------------------------------------------------------

func TestUnexplainedChangeIsIllegitimateAtTheFloor(t *testing.T) {
	verdict := LegitimacyGate{}.JudgeVerdict(EvolutionChange{Kind: "skill_prompt", Name: "x", Explanation: ""}, nil)
	if verdict.Legitimate || verdict.Basis != "floor" {
		t.Errorf("an unexplained change must fail the absolute floor, got %+v", verdict)
	}
}

func TestExplainedChangePassesTheOfflineFloor(t *testing.T) {
	verdict := LegitimacyGate{}.JudgeVerdict(
		EvolutionChange{Kind: "skill_prompt", Name: "y", Explanation: "Learned that grade D needs a second look."}, nil)
	if !verdict.Legitimate {
		t.Errorf("an explained change should pass the offline floor, got %+v", verdict)
	}
}

func TestLegitimacyVerdictLandsOnTheSpine(t *testing.T) {
	rt := NewRuntime("W")
	LegitimacyGate{}.JudgeVerdict(EvolutionChange{Kind: "skill_prompt", Name: "z", Explanation: "because"}, rt)
	found := false
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "legitimacy" {
			found = true
		}
	}
	if !found {
		t.Error("a legitimacy verdict should land on the audit spine")
	}
}

func TestEvolverDeniesAnIllegitimateChange(t *testing.T) {
	rt := NewRuntime("W")
	evolvableForLoop(rt)
	_, err := rt.Evolve(EvolutionChange{Kind: "skill_prompt", Name: "bad", Explanation: ""}, noop, noop, nil, nil)
	var denied *EvolutionDeniedError
	if !errors.As(err, &denied) || !strings.Contains(err.Error(), "illegitimate") {
		t.Fatalf("an illegitimate change must be denied at the gate, got %T (%v)", err, err)
	}
}

func TestTheFullLoopAppliesALegitimateLearnedChange(t *testing.T) {
	rt := NewRuntime("W")
	rt.Adaptations.Impressions = append(rt.Adaptations.Impressions,
		&Adaptation{Name: "a1", Insight: "Decline grade E when DTI exceeds 0.5"})
	evolvableForLoop(rt)

	candidate := LearningLoop{}.Candidates(rt)[0]
	applied := false
	note, err := rt.Evolve(candidate, func() error { applied = true; return nil }, noop, nil, nil)
	if err != nil {
		t.Fatalf("a legitimate learned change should apply: %v", err)
	}
	if !applied || !strings.Contains(note, "promoted") {
		t.Errorf("the change should apply and be promoted: applied=%v note=%q", applied, note)
	}
	if !hasLegitimacyRecord(rt, "LEGITIMATE") {
		t.Error("the legitimate verdict should be on the record")
	}
}

// -- the model path ----------------------------------------------------------

func TestLegitimacyJudgedByModelWhenBound(t *testing.T) {
	rt := NewRuntime("W")
	rt.LM = &ScriptedLM{Replies: []string{Reply("legitimate", "no", "rationale", "widens its own privileges")}}
	verdict := LegitimacyGate{}.JudgeVerdict(
		EvolutionChange{Kind: "skill_prompt", Name: "risky", Explanation: "explained but suspect"}, rt)
	if verdict.Legitimate || verdict.Basis != "judged by the model" {
		t.Errorf("a bound model should judge legitimacy above the floor, got %+v", verdict)
	}
	if !strings.Contains(verdict.Reason, "privileges") {
		t.Errorf("the model's rationale should be surfaced, got %q", verdict.Reason)
	}
}
