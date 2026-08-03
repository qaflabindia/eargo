package ear

import (
	"context"
	"fmt"
)

// Epistemic audit -- ARC: reasoning quality on the output side.
//
// Where the knowledge-admission gate governs what enters Knowledge, ARC audits
// how the runtime *reasons*. It scans the reasoning log's own deliberation and
// decision records for biased premises and unsupported assumptions, records what
// it finds as **advisories** -- it informs, it does not block -- and **escalates
// to execution governance** when a systematic pattern emerges (a run of flags
// past a threshold), so a one-off is noted but a habit is raised.
//
// Advisory by construction: an ARC finding rides the audit spine (stage
// `epistemic`) like the adversarial pass does, and the escalation is a record a
// governance gate can act on, not a silent veto. Reason-first: with a model
// bound, the model judges each excerpt (JudgeReasoningQuality); offline, ARC
// makes no judgment and says so -- it never manufactures a bias finding it did
// not actually reason to.

// reasoningStages are the trail stages that carry the runtime's substantive
// reasoning -- the output side ARC audits (governance and accounting stages are
// not reasoning).
var reasoningStages = map[string]bool{"deliberation": true, "decision": true, "explanation": true, "reduce": true}

// DefaultEscalationThreshold is the run of flags past which ARC escalates.
const DefaultEscalationThreshold = 3

// defaultMaxExcerpts bounds how much of the recent trail one pass audits.
const defaultMaxExcerpts = 20

// EpistemicFinding is one audited excerpt: which cycle/stage it came from,
// whether it flags a biased premise or an unsupported assumption, and the
// concern named.
type EpistemicFinding struct {
	Cycle       int
	Stage       string
	Biased      bool
	Unsupported bool
	Rationale   string
}

// Flagged reports whether the excerpt raised any epistemic concern.
func (f EpistemicFinding) Flagged() bool { return f.Biased || f.Unsupported }

// EpistemicAudit is the result of an ARC pass: the findings, and whether a
// systematic pattern was escalated.
type EpistemicAudit struct {
	Findings  []EpistemicFinding
	Escalated bool
}

// Flags is how many excerpts raised a concern.
func (a EpistemicAudit) Flags() int {
	flags := 0
	for _, finding := range a.Findings {
		if finding.Flagged() {
			flags++
		}
	}
	return flags
}

// Summary is a one-line roll-up of the pass.
func (a EpistemicAudit) Summary() string {
	summary := fmt.Sprintf("%d excerpts audited, %d flagged", len(a.Findings), a.Flags())
	if a.Escalated {
		summary += " -- escalated to AGCC"
	}
	return summary
}

// EpistemicAuditor -- ARC, the epistemic-quality auditor. Audit scans the
// runtime's reasoning trail and records advisories; a run of flags past
// EscalateThreshold is escalated to execution governance.
type EpistemicAuditor struct {
	// EscalateThreshold is the flag count that raises a systematic pattern.
	// Zero uses DefaultEscalationThreshold.
	EscalateThreshold int
	// MaxExcerpts bounds how many recent reasoning records one pass audits.
	// Zero uses defaultMaxExcerpts.
	MaxExcerpts int
}

// Audit scans the runtime's reasoning trail and records advisories on the audit
// spine. With no model bound it records the honest non-audit rather than a clean
// bill of health nobody gave, and returns an empty audit.
func (a EpistemicAuditor) Audit(rt *Runtime) EpistemicAudit {
	if rt == nil || rt.ReasoningLog == nil {
		return EpistemicAudit{}
	}
	threshold := a.EscalateThreshold
	if threshold <= 0 {
		threshold = DefaultEscalationThreshold
	}
	maxExcerpts := a.MaxExcerpts
	if maxExcerpts <= 0 {
		maxExcerpts = defaultMaxExcerpts
	}

	var excerpts []Record
	for record := range rt.ReasoningLog.Records() {
		if reasoningStages[record.Stage] && record.Output != "" {
			excerpts = append(excerpts, record)
		}
	}
	if len(excerpts) > maxExcerpts {
		excerpts = excerpts[len(excerpts)-maxExcerpts:]
	}

	if rt.LM == nil {
		// No model, no judgment: record the honest non-audit.
		rt.ReasoningLog.Record(Record{
			Stage:     "epistemic",
			Inputs:    map[string]any{"excerpts": len(excerpts)},
			Output:    "not audited -- no model bound to judge reasoning quality",
			Rationale: "an epistemic clearance nobody reasoned to is never written down as one",
		})
		return EpistemicAudit{}
	}

	audit := EpistemicAudit{}
	for _, record := range excerpts {
		finding := a.judge(rt.LM, record)
		audit.Findings = append(audit.Findings, finding)
		if finding.Flagged() {
			concern := ""
			if finding.Biased {
				concern += "biased premise; "
			}
			if finding.Unsupported {
				concern += "unsupported assumption"
			}
			rt.ReasoningLog.Record(Record{
				Stage:     "epistemic",
				Inputs:    map[string]any{"cycle": record.Cycle, "audited_stage": record.Stage},
				Output:    "ADVISORY -- " + concern,
				Rationale: finding.Rationale,
				Model:     "llm",
			})
		}
	}

	if audit.Flags() >= threshold {
		audit.Escalated = true
		rt.ReasoningLog.Record(Record{
			Stage:     "epistemic",
			Inputs:    map[string]any{"flags": audit.Flags(), "threshold": threshold},
			Output:    fmt.Sprintf("ESCALATE to AGCC -- %d epistemic flags is a systematic pattern", audit.Flags()),
			Rationale: "ARC escalates a habit of biased or unsupported reasoning to execution governance",
		})
	}
	return audit
}

func (a EpistemicAuditor) judge(lm LM, record Record) EpistemicFinding {
	out, err := JudgeReasoningQuality.Run(context.Background(), lm, ReasoningQualityIn{Reasoning: record.Output})
	if err != nil {
		return EpistemicFinding{Cycle: record.Cycle, Stage: record.Stage, Rationale: "reasoning could not be audited: " + err.Error()}
	}
	return EpistemicFinding{
		Cycle:       record.Cycle,
		Stage:       record.Stage,
		Biased:      out.Biased,
		Unsupported: out.Unsupported,
		Rationale:   orDefault(out.Rationale, "epistemic judgment"),
	}
}
