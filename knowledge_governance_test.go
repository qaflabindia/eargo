package ear

import (
	"strings"
	"testing"
)

func knowledgeRuntime() *Runtime {
	rt := NewRuntime("K")
	rt.Librarian = &Librarian{Knowledge: &Knowledge{}}
	return rt
}

func TestAdmitOfflineFloorRefusesNoContent(t *testing.T) {
	rt := knowledgeRuntime()
	admission, err := (&KnowledgeGate{}).Admit(rt, "some-source", "doc.md", "   ", false)
	if err != nil {
		t.Fatal(err)
	}
	if admission.Admitted {
		t.Error("empty content must never be admitted")
	}
}

func TestAdmitOfflineFloorRefusesNoSource(t *testing.T) {
	rt := knowledgeRuntime()
	admission, err := (&KnowledgeGate{}).Admit(rt, "", "doc.md", "some real content here", false)
	if err != nil {
		t.Fatal(err)
	}
	if admission.Admitted {
		t.Error("an unsourced claim must not be admitted offline")
	}
}

func TestAdmitOfflineFloorAdmitsSubstantiveSourcedClaim(t *testing.T) {
	rt := knowledgeRuntime()
	long := strings.Repeat("a genuinely substantive and specific sourced sentence ", 6)
	admission, err := (&KnowledgeGate{}).Admit(rt, "annual-report", "doc.md", long, false)
	if err != nil {
		t.Fatal(err)
	}
	if !admission.Admitted {
		t.Errorf("a long, sourced claim should clear the offline floor: %+v", admission)
	}
	if rt.Librarian.Knowledge.Len() != 1 {
		t.Errorf("an admitted claim should be chunked into knowledge, got %d passages", rt.Librarian.Knowledge.Len())
	}
}

func TestAdmitOfflineFloorRefusesTerseClaim(t *testing.T) {
	rt := knowledgeRuntime()
	admission, err := (&KnowledgeGate{}).Admit(rt, "a-source", "doc.md", "short claim", false)
	if err != nil {
		t.Fatal(err)
	}
	if admission.Admitted {
		t.Error("a terse claim should not clear the offline floor")
	}
	if rt.Librarian.Knowledge.Len() != 0 {
		t.Error("a refused claim must not be chunked in")
	}
}

func TestAdmitRequiresALibrarian(t *testing.T) {
	rt := NewRuntime("K") // no Librarian
	if _, err := (&KnowledgeGate{}).Admit(rt, "s", "f.md", "x", false); err == nil {
		t.Error("admitting with no Librarian to hold Knowledge should error")
	}
}

func TestAdmitWithModelJudgesAndRecords(t *testing.T) {
	rt := knowledgeRuntime()
	rt.LM = &ScriptedLM{Replies: []string{Reply("admit", "yes", "score", "0.8", "rationale", "well sourced")}}
	admission, err := (&KnowledgeGate{}).Admit(rt, "verified-source", "doc.md", "a claim", false)
	if err != nil {
		t.Fatal(err)
	}
	if !admission.Admitted || admission.Score != 0.8 {
		t.Errorf("admission = %+v", admission)
	}
	var records int
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "ingest" {
			records++
		}
	}
	if records != 1 {
		t.Errorf("expected 1 ingest record, got %d", records)
	}
}

func TestAdmitRefusesOnContradictionUnlessAllowed(t *testing.T) {
	rt := knowledgeRuntime()
	rt.Librarian.Knowledge.Passages = []Passage{{Source: "old-doc", Text: "the sky is green"}}
	rt.LM = &ScriptedLM{Replies: []string{
		Reply("admit", "yes", "score", "0.7", "rationale", "plausible"),
		Reply("contradicts", "yes", "passage", "old-doc", "rationale", "conflicts with old-doc"),
	}}
	admission, err := (&KnowledgeGate{}).Admit(rt, "new-doc", "doc.md", "the sky is blue", false)
	if err != nil {
		t.Fatal(err)
	}
	if admission.Admitted {
		t.Error("a contradicting claim should be refused unless explicitly allowed")
	}
	if !strings.Contains(admission.Reason, "old-doc") {
		t.Errorf("the refusal should name the contradicted source: %q", admission.Reason)
	}
}

func TestSupersedeRetiresThenAdmits(t *testing.T) {
	rt := knowledgeRuntime()
	rt.Librarian.Knowledge.Passages = []Passage{{Source: "old-doc", Text: "stale fact"}}
	rt.LM = &ScriptedLM{Default: Reply("admit", "yes", "score", "0.8", "rationale", "ok", "contradicts", "no")}
	admission, err := (&KnowledgeGate{}).Supersede(rt, "old-doc", "new-doc", "doc.md", "fresh fact")
	if err != nil {
		t.Fatal(err)
	}
	if !admission.Admitted {
		t.Errorf("supersede should admit the new claim: %+v", admission)
	}
	for _, p := range rt.Librarian.Knowledge.Passages {
		if p.Source == "old-doc" {
			t.Error("the superseded passage should have been retired")
		}
	}
}

func TestRetireRemovesMatchingPassagesAndRecords(t *testing.T) {
	rt := knowledgeRuntime()
	rt.Librarian.Knowledge.Passages = []Passage{
		{Source: "keep-me", Text: "a"}, {Source: "drop-me", Text: "b"},
	}
	retired := (&KnowledgeGate{}).Retire(rt, "drop-me")
	if retired != 1 || rt.Librarian.Knowledge.Len() != 1 {
		t.Fatalf("retire should remove exactly the matching passage, retired=%d remaining=%d", retired, rt.Librarian.Knowledge.Len())
	}
	var records int
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "ingest" && strings.Contains(rec.Output, "RETIRED") {
			records++
		}
	}
	if records != 1 {
		t.Error("a retirement should leave a record")
	}
}
