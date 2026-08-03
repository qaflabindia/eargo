package ear

import (
	"context"
	"fmt"
	"strings"
)

// The evolution loop -- ALCC learns, AAWDFC judges legitimacy, and the existing
// evolution gate applies.
//
// EAR already gates self-modification: EnableEvolution(policy) and the Evolver,
// which walks every proposed change through the EvolutionPolicy's fences. This
// closes the loop constitutionally by adding the two cognitive-plane steps that
// come *before* the gate:
//
//  1. ALCC turns Experience into candidates. LearningLoop.Candidates reads the
//     runtime's distilled Adaptations and proposes each as an EvolutionChange --
//     a candidate the runtime might make to itself. Proposing is not applying.
//  2. AAWDFC judges legitimacy. Before any machine-created change is applied,
//     LegitimacyGate.Judge decides whether it is *fit to exist* -- explained,
//     constitutionally compatible, structurally coherent. The Evolver consults
//     Runtime.LegitimacyGate before it runs apply, so an illegitimate change is
//     refused on the record, never applied.
//  3. The Evolver's own verdicts still gate application. Nothing here bypasses
//     the gate everything else passes through.
//
// Reason-first above a deterministic floor throughout: with a model bound the
// model judges legitimacy (JudgeWorkflowLegitimacy); offline a structural floor
// stands in and says so.

// LegitimacyVerdict is AAWDFC's verdict on a machine-created change: fit to
// exist, or not, and why.
type LegitimacyVerdict struct {
	Legitimate bool
	Reason     string
	Basis      string
}

// LegitimacyGate -- AAWDFC, workflow legitimacy and synthesis governance. It
// judges whether a machine-created change is fit to exist before the Evolver
// applies it, and satisfies the LegitimacyJudge seam Evolver.Propose consults.
//
// The floor is absolute: a change with no explanation is never legitimate (an
// unexplained self-modification cannot be reviewed). Above the floor, legitimacy
// -- constitutional fit and structural coherence -- is a judgment: the model
// decides when one is bound, a permissive structural check stands in offline.
type LegitimacyGate struct{}

// Judge is the LegitimacyJudge seam: it returns whether the change is legitimate
// and the reason, recording the verdict on the trail.
func (g LegitimacyGate) Judge(change EvolutionChange, rt *Runtime) (bool, string) {
	verdict := g.JudgeVerdict(change, rt)
	return verdict.Legitimate, verdict.Reason
}

// JudgeVerdict is the full ruling, carrying the basis (floor / offline / model)
// alongside the decision.
func (g LegitimacyGate) JudgeVerdict(change EvolutionChange, rt *Runtime) LegitimacyVerdict {
	// The floor: an unexplained change cannot be judged legitimate.
	if strings.TrimSpace(change.Explanation) == "" {
		verdict := LegitimacyVerdict{
			Legitimate: false,
			Reason:     "no explanation -- a machine-created change with no stated purpose cannot be judged legitimate",
			Basis:      "floor",
		}
		g.record(rt, change, verdict)
		return verdict
	}

	var verdict LegitimacyVerdict
	if rt != nil && rt.LM != nil {
		verdict = g.judgeWithModel(rt.LM, change, rt)
	} else {
		// Offline: the floor already passed (there is an explanation), so the
		// structural check accepts, labelled a fallback -- a legitimacy ruling
		// the model did not make is not dressed up as one.
		verdict = LegitimacyVerdict{
			Legitimate: true,
			Reason:     "explained and structurally acceptable to the offline floor (no model to judge constitutional fit)",
			Basis:      "deterministic floor (no model)",
		}
	}
	g.record(rt, change, verdict)
	return verdict
}

func (g LegitimacyGate) judgeWithModel(lm LM, change EvolutionChange, rt *Runtime) LegitimacyVerdict {
	out, err := JudgeWorkflowLegitimacy.Run(context.Background(), lm, WorkflowLegitimacyIn{
		Kind:         change.Kind,
		Name:         orDefault(change.Name, "(unnamed)"),
		Description:  orDefault(change.Description, "(none)"),
		Explanation:  change.Explanation,
		Constitution: constitutionSummary(rt),
	})
	if err != nil {
		return LegitimacyVerdict{Legitimate: false, Reason: "legitimacy could not be judged: " + err.Error(), Basis: "judged by the model"}
	}
	return LegitimacyVerdict{
		Legitimate: out.Legitimate,
		Reason:     orDefault(out.Rationale, "judged by the model"),
		Basis:      "judged by the model",
	}
}

// constitutionSummary names the runtime-scope policies the change must fit
// within -- the governing constitution, in brief.
func constitutionSummary(rt *Runtime) string {
	if rt == nil || len(rt.Policies) == 0 {
		return "(no runtime-scope constitution attached)"
	}
	names := make([]string, 0, len(rt.Policies))
	for i, policy := range rt.Policies {
		if i >= 20 {
			break
		}
		names = append(names, policy.Name)
	}
	return strings.Join(names, "; ")
}

func (LegitimacyGate) record(rt *Runtime, change EvolutionChange, verdict LegitimacyVerdict) {
	if rt == nil || rt.ReasoningLog == nil {
		return
	}
	label := "ILLEGITIMATE"
	if verdict.Legitimate {
		label = "LEGITIMATE"
	}
	model := ""
	if verdict.Basis == "judged by the model" {
		model = "llm"
	}
	rt.ReasoningLog.Record(Record{
		Stage:     "legitimacy",
		Inputs:    map[string]any{"kind": change.Kind, "name": change.Name, "basis": verdict.Basis},
		Output:    label + " -- " + change.Label(),
		Rationale: verdict.Reason,
		Model:     model,
	})
}

// LearningLoop -- ALCC, turns Experience into candidate self-improvements. It
// reads the runtime's distilled Adaptations and proposes each as an
// EvolutionChange the runtime *might* make to itself. Proposing is not applying;
// every candidate still walks the AAWDFC legitimacy gate and the Evolver's
// fences before anything changes.
type LearningLoop struct {
	// Kind is the change kind proposed candidates carry. Empty defaults to
	// "skill_prompt".
	Kind string
}

// Candidates are the change proposals distilled from the runtime's adaptations.
// Each standing impression with an insight becomes one proposed change, carrying
// its provenance as the required explanation (so it can clear the legitimacy
// floor).
func (l LearningLoop) Candidates(rt *Runtime) []EvolutionChange {
	if rt == nil || rt.Adaptations == nil {
		return nil
	}
	kind := orDefault(l.Kind, "skill_prompt")
	var changes []EvolutionChange
	for index, adaptation := range rt.Adaptations.Impressions {
		if adaptation == nil {
			continue
		}
		insight := strings.TrimSpace(adaptation.Insight)
		if insight == "" {
			continue
		}
		changes = append(changes, EvolutionChange{
			Kind:        kind,
			Name:        fmt.Sprintf("learned-improvement-%d", index+1),
			Description: "Fold a learned adaptation into the stack: " + firstChars(insight, 120),
			Explanation: "ALCC distilled this from repeated Experience: " + insight,
			Payload:     map[string]any{"insight": insight, "origin": "alcc"},
		})
	}
	return changes
}
