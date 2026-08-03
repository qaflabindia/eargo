package ear

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Knowledge governance -- AKC: nothing enters Knowledge ungoverned.
//
// The cognitive plane's ingestion gate. A claim does not reach the runtime's
// Knowledge corpus by being written to a file; it is *admitted* -- validated
// for form and source, scored epistemically, and checked for contradiction
// against what the base already holds -- and only then chunked in via
// Knowledge.AddDocument. Contradiction and retirement are lifecycle events that
// remove or supersede passages. Every admission, rejection and retirement lands
// on the one audit spine (stage `ingest`).
//
// Reason-first, above a deterministic floor -- the same division EAR draws
// everywhere. With a model bound, the model judges the claim's epistemic
// quality (JudgeKnowledgeAdmission) and any contradiction (JudgeContradiction);
// offline, a deterministic structural floor stands in and says so: a claim with
// no source or no real content is refused, and a short claim scores below a
// long, specific one. A judgment nobody made is never written down as one.

// DefaultAdmissionThreshold is the offline floor's admission score.
const DefaultAdmissionThreshold = 0.5

// Admission is the verdict on one claim: whether it was admitted, its
// epistemic score, why, and the passage it contradicted (if any).
type Admission struct {
	Admitted    bool
	Score       float64
	Reason      string
	Contradicts string
	Basis       string
}

// KnowledgeGate -- AKC, the governed door into Knowledge. Admit is the only
// sanctioned way a claim enters the corpus; Retire and Supersede are the
// lifecycle events that remove or replace what is already there.
type KnowledgeGate struct {
	// Threshold is the offline floor's admission score. Zero uses
	// DefaultAdmissionThreshold.
	Threshold float64
}

// NewKnowledgeGate builds a gate at the default admission threshold.
func NewKnowledgeGate() *KnowledgeGate { return &KnowledgeGate{Threshold: DefaultAdmissionThreshold} }

func (g *KnowledgeGate) threshold() float64 {
	if g.Threshold <= 0 {
		return DefaultAdmissionThreshold
	}
	return g.Threshold
}

// Admit admits a claim into the runtime's knowledge, if it passes. It judges
// epistemic quality and contradiction, adds the document only on a pass, and
// records the outcome on the trail. A contradiction refuses admission unless
// allowContradiction (then the contradicted passage is superseded).
func (g *KnowledgeGate) Admit(rt *Runtime, sourceName, filename, text string, allowContradiction bool) (Admission, error) {
	knowledge, err := knowledgeOf(rt)
	if err != nil {
		return Admission{}, err
	}

	var admission Admission
	if rt.LM != nil {
		admission = g.judge(rt.LM, knowledge, sourceName, text)
	} else {
		admission = g.floor(sourceName, text)
	}

	contradicted := admission.Contradicts
	if contradicted != "" && !allowContradiction {
		admission.Admitted = false
		admission.Reason = fmt.Sprintf("contradicts existing passage '%s' -- refused (supersede explicitly to replace it)", contradicted)
	} else if contradicted != "" && allowContradiction {
		g.Retire(rt, contradicted)
	}

	if admission.Admitted {
		knowledge.AddDocument(sourceName, filename, text)
	}

	if rt.ReasoningLog != nil {
		verdict := "REFUSED"
		if admission.Admitted {
			verdict = "ADMITTED"
		}
		model := ""
		if rt.LM != nil {
			model = "llm"
		}
		rt.ReasoningLog.Record(Record{
			Stage: "ingest",
			Inputs: map[string]any{
				"source": sourceName, "filename": filename, "score": admission.Score,
				"contradiction": contradicted, "basis": admission.Basis,
			},
			Output:    fmt.Sprintf("%s (score %.2f) -- %s/%s", verdict, admission.Score, sourceName, filename),
			Rationale: admission.Reason,
			Model:     model,
		})
	}
	return admission, nil
}

// Retire removes every passage whose source names sourceSubstring -- the
// retirement lifecycle event. Returns how many were retired, on the record.
func (g *KnowledgeGate) Retire(rt *Runtime, sourceSubstring string) int {
	knowledge, err := knowledgeOf(rt)
	if err != nil {
		return 0
	}
	wanted := strings.ToLower(sourceSubstring)
	before := len(knowledge.Passages)
	kept := knowledge.Passages[:0:0]
	for _, p := range knowledge.Passages {
		if !strings.Contains(strings.ToLower(p.Source), wanted) {
			kept = append(kept, p)
		}
	}
	knowledge.Passages = kept
	retired := before - len(knowledge.Passages)
	if rt.ReasoningLog != nil && retired > 0 {
		rt.ReasoningLog.Record(Record{
			Stage:     "ingest",
			Inputs:    map[string]any{"retired_source": sourceSubstring, "retired": retired},
			Output:    fmt.Sprintf("RETIRED %d passage(s) matching '%s'", retired, sourceSubstring),
			Rationale: "knowledge lifecycle: a superseded or withdrawn claim is retired, not left to mislead",
		})
	}
	return retired
}

// Supersede retires the passages matching oldSourceSubstring and admits the new
// claim in their place -- one lifecycle event, on the record.
func (g *KnowledgeGate) Supersede(rt *Runtime, oldSourceSubstring, sourceName, filename, text string) (Admission, error) {
	g.Retire(rt, oldSourceSubstring)
	return g.Admit(rt, sourceName, filename, text, true)
}

// -- the two paths ------------------------------------------------------------

func (g *KnowledgeGate) judge(lm LM, knowledge *Knowledge, sourceName, text string) Admission {
	existing := existingSummary(knowledge)
	out, err := JudgeKnowledgeAdmission.Run(context.Background(), lm, KnowledgeAdmissionIn{
		Claim: text, Source: orDefault(sourceName, "(unstated)"), Existing: existing,
	})
	if err != nil {
		return Admission{Admitted: false, Reason: "admission could not be judged: " + err.Error(), Basis: "judged by the model"}
	}
	score := readAdmissionScore(out.Score)
	admission := Admission{
		Admitted: out.Admit,
		Score:    score,
		Reason:   orDefault(out.Rationale, "judged by the model"),
		Basis:    "judged by the model",
	}
	if out.Admit && len(knowledge.Passages) > 0 {
		conflict, err := JudgeContradiction.Run(context.Background(), lm, ContradictionIn{
			NewClaim: text, ExistingPassages: existingPassages(knowledge),
		})
		if err == nil && conflict.Contradicts {
			admission.Contradicts = orDefault(conflict.Passage, "an existing passage")
		}
	}
	return admission
}

// floor is the deterministic structural floor, offline: a claim needs a source
// and real content; the score is a transparent heuristic of length and
// sourcing, never an invented certainty.
func (g *KnowledgeGate) floor(sourceName, text string) Admission {
	content := strings.TrimSpace(text)
	if content == "" {
		return Admission{Admitted: false, Score: 0.0, Reason: "no content to admit", Basis: "deterministic floor (no model)"}
	}
	if strings.TrimSpace(sourceName) == "" {
		return Admission{Admitted: false, Score: 0.2,
			Reason: "no source declared -- an unsourced claim is not admitted offline", Basis: "deterministic floor (no model)"}
	}
	// A longer, sourced claim scores higher than a terse one -- a coarse
	// stand-in for epistemic quality, labelled as exactly that.
	words := len(strings.Fields(content))
	score := 0.4 + float64(words)/200.0
	if score > 0.9 {
		score = 0.9
	}
	admitted := score >= g.threshold()
	reason := "too terse to admit without a model to judge it"
	if admitted {
		reason = "sourced and substantive enough for the offline floor"
	}
	return Admission{Admitted: admitted, Score: score, Reason: reason, Basis: "deterministic floor (no model)"}
}

func readAdmissionScore(value string) float64 {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) == 0 {
		return 0.5
	}
	score, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0.5
	}
	if score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}

func existingSummary(k *Knowledge) string {
	limit := len(k.Passages)
	if limit > 20 {
		limit = 20
	}
	if limit == 0 {
		return "(empty)"
	}
	sources := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		sources = append(sources, k.Passages[i].Source)
	}
	return strings.Join(sources, "; ")
}

func existingPassages(k *Knowledge) string {
	limit := len(k.Passages)
	if limit > 20 {
		limit = 20
	}
	lines := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		p := k.Passages[i]
		text := p.Text
		if len(text) > 200 {
			text = text[:200]
		}
		lines = append(lines, fmt.Sprintf("[%s] %s", p.Source, text))
	}
	return strings.Join(lines, "\n")
}

// knowledgeOf is the runtime's Knowledge corpus, created and attached if absent
// so a runtime that declared no knowledge sources can still be governed into
// holding some. Errors when the runtime has no Librarian to hold it.
func knowledgeOf(rt *Runtime) (*Knowledge, error) {
	if rt.Librarian == nil {
		return nil, errors.New("runtime has no Librarian to hold Knowledge")
	}
	if rt.Librarian.Knowledge == nil {
		rt.Librarian.Knowledge = &Knowledge{}
	}
	return rt.Librarian.Knowledge, nil
}
