package ear

import (
	"context"
	"testing"
	"time"
)

func TestTrailChainVerifies(t *testing.T) {
	rt := buildRuntime()
	for i := 0; i < 3; i++ {
		if _, err := rt.Reason(context.Background(), NewIntent("Underwrite a loan",
			map[string]any{"loan_amount": 20000.0, "debt_to_income": 0.28}), nil); err != nil {
			t.Fatal(err)
		}
	}
	ok, detail := rt.ReasoningLog.Verify()
	if !ok {
		t.Fatalf("intact trail should verify: %s", detail)
	}
	// Every record carries a chain link.
	for rec := range rt.ReasoningLog.Records() {
		if rec.Chain == "" {
			t.Fatalf("record %q has no chain link", rec.Stage)
		}
	}
}

func TestTrailChainDetectsTampering(t *testing.T) {
	rt := buildRuntime()
	_, _ = rt.Reason(context.Background(), NewIntent("Underwrite a loan",
		map[string]any{"loan_amount": 20000.0, "debt_to_income": 0.28}), nil)

	// Tamper with a stored record's output; the chain must catch it.
	log := rt.ReasoningLog
	if len(log.Cycles) == 0 || len(log.Cycles[0].Records) == 0 {
		t.Fatal("no records to tamper with")
	}
	log.Cycles[0].Records[0].Output = "FORGED"

	ok, detail := log.Verify()
	if ok {
		t.Fatal("a tampered trail must not verify")
	}
	if detail == "" {
		t.Error("verify should name where the chain broke")
	}
}

// TestVerifyStaysIntactAfterRetentionRotation is the regression for the chain /
// retention conflict: an authorized rotation drops whole cycles, and the chain
// over the records that remain must stay verifiable rather than raising a false
// tamper alarm -- while a later edit to a retained record is still caught.
func TestVerifyStaysIntactAfterRetentionRotation(t *testing.T) {
	l := &ReasoningLog{}
	l.BeginCycle(NewIntent("old", nil))
	l.Record(Record{Stage: "reason", Output: "old decision"})
	l.BeginCycle(NewIntent("recent", nil))
	l.Record(Record{Stage: "reason", Output: "recent decision"})

	// Age the first cycle past a 1-day window and rotate it out.
	l.Cycles[0].Started = time.Now().Add(-48 * time.Hour)
	if removed := l.Rotate(1, time.Now()); removed != 1 {
		t.Fatalf("expected to rotate 1 cycle, rotated %d", removed)
	}

	ok, detail := l.Verify()
	if !ok {
		t.Fatalf("retained trail must verify after authorized rotation: %s", detail)
	}

	// Tamper-evidence must survive the re-anchor: editing a retained record
	// still breaks the chain.
	last := &l.Cycles[len(l.Cycles)-1]
	last.Records[len(last.Records)-1].Output = "FORGED"
	if ok, _ := l.Verify(); ok {
		t.Error("editing a retained record after rotation must still break the chain")
	}
}
