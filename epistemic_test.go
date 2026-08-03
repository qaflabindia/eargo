package ear

import (
	"strings"
	"testing"
)

func epistemicRecords(rt *Runtime) []Record {
	var out []Record
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "epistemic" {
			out = append(out, rec)
		}
	}
	return out
}

func TestARCOfflineIsAnHonestNonAudit(t *testing.T) {
	rt := NewRuntime("A")
	rt.ReasoningLog.Record(Record{Stage: "deliberation", Output: "Approve because the applicant is young."})

	audit := (EpistemicAuditor{}).Audit(rt)
	if len(audit.Findings) != 0 {
		t.Errorf("offline ARC should make no findings, got %d", len(audit.Findings))
	}
	records := epistemicRecords(rt)
	if len(records) == 0 || !strings.Contains(records[len(records)-1].Output, "not audited") {
		t.Errorf("offline ARC should record an honest non-audit, got %+v", records)
	}
}

func TestARCReturnsEmptyWithoutALog(t *testing.T) {
	if audit := (EpistemicAuditor{}).Audit(nil); len(audit.Findings) != 0 {
		t.Error("ARC over a nil runtime should return an empty audit")
	}
	rt := &Runtime{} // no ReasoningLog
	if audit := (EpistemicAuditor{}).Audit(rt); len(audit.Findings) != 0 {
		t.Error("ARC over a runtime with no log should return an empty audit")
	}
}

func TestARCAuditsOnlyReasoningStages(t *testing.T) {
	rt := NewRuntime("A")
	rt.LM = &ScriptedLM{Default: Reply("biased", "no", "unsupported", "no", "rationale", "sound")}
	rt.ReasoningLog.Record(Record{Stage: "deliberation", Output: "reasoned decision"})
	rt.ReasoningLog.Record(Record{Stage: "policy", Output: "complies"})       // governance -- not reasoning
	rt.ReasoningLog.Record(Record{Stage: "decision", Output: "final answer"}) // reasoning
	rt.ReasoningLog.Record(Record{Stage: "explanation", Output: ""})          // empty -- skipped

	audit := (EpistemicAuditor{}).Audit(rt)
	if len(audit.Findings) != 2 {
		t.Fatalf("only non-empty reasoning-stage records should be audited, got %d", len(audit.Findings))
	}
	if audit.Flags() != 0 {
		t.Errorf("sound reasoning should raise no flags, got %d", audit.Flags())
	}
}

func TestARCRecordsAdvisoriesAndEscalatesASystematicPattern(t *testing.T) {
	rt := NewRuntime("A")
	// Every excerpt judged as resting on a biased premise.
	rt.LM = &ScriptedLM{Default: Reply("biased", "yes", "unsupported", "no", "rationale", "one-sided framing")}
	for i := 0; i < 3; i++ {
		rt.ReasoningLog.Record(Record{Stage: "deliberation", Output: "Approve because the applicant is young."})
	}

	audit := (EpistemicAuditor{}).Audit(rt)
	if audit.Flags() != 3 {
		t.Fatalf("each flagged excerpt should count, got %d flags", audit.Flags())
	}
	if !audit.Escalated {
		t.Error("a run of flags past the threshold should escalate")
	}

	records := epistemicRecords(rt)
	advisories, escalations := 0, 0
	for _, rec := range records {
		if strings.HasPrefix(rec.Output, "ADVISORY") {
			advisories++
		}
		if strings.HasPrefix(rec.Output, "ESCALATE") {
			escalations++
		}
	}
	if advisories != 3 || escalations != 1 {
		t.Errorf("expected 3 advisories and 1 escalation, got %d and %d", advisories, escalations)
	}
	if !strings.Contains(audit.Summary(), "escalated") {
		t.Errorf("the summary should note the escalation, got %q", audit.Summary())
	}
}

func TestARCBelowThresholdDoesNotEscalate(t *testing.T) {
	rt := NewRuntime("A")
	rt.LM = &ScriptedLM{Default: Reply("biased", "yes", "unsupported", "no", "rationale", "one-sided")}
	rt.ReasoningLog.Record(Record{Stage: "deliberation", Output: "Approve because young."})

	audit := (EpistemicAuditor{EscalateThreshold: 3}).Audit(rt)
	if audit.Flags() != 1 || audit.Escalated {
		t.Errorf("a single flag is an advisory, not a systematic pattern: flags=%d escalated=%v", audit.Flags(), audit.Escalated)
	}
}
