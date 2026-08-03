package ear

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Evolution -- governed self-modification, configured, never assumed.
//
// EAR already lets a runtime change itself in narrow, recorded ways: an
// Acquirer declares new tools mid-deliberation, an Optimizer refines skill
// prompts, adaptations distil standing lessons. Evolution is the governance
// layer over all of that: an EvolutionPolicy says which *kinds* of change the
// runtime may make to itself, which are off the table entirely, and what every
// permitted change must carry before it is promoted -- a sandbox to trial in,
// an evaluation to pass, an explanation on the record, a human approval for the
// sensitive kinds, and a rollback so no change is a one-way door.
//
// The posture is default-deny three times over. A runtime that never called
// EnableEvolution refuses every proposed change. An enabled runtime refuses any
// kind its policy does not explicitly allow -- an unlisted kind is denied,
// never inferred to be fine. And a prohibited kind is refused even if it is
// also listed as allowed: the prohibition always wins, so governance machinery
// (hard policies, approval authority, audit logging, data-access boundaries)
// can be fenced off in one place and no allow-list mistake ever opens the
// fence.
//
// The split of labour is the same as everywhere else in this runtime: the
// change itself may be model-proposed (a refined prompt, a generated tool
// adapter), but *whether it lands* is enforced in code -- Evolver.Propose walks
// the policy's gates in order, records every refusal, park and promotion as an
// `evolution` trail record, applies the change only once every gate is passed,
// evaluates the changed runtime, and rolls back on a failed evaluation or a
// crashed apply. A human approval reuses the same ApprovalVerdict and
// ApprovalRequiredError park as policy.md's gates: the model never waives its
// own gate.
//
// Kinds are plain words, matched case- and punctuation-insensitively like every
// other cross-reference in the stack ("skill prompt", "skill-prompt" and
// "skill_prompt" are the same kind). The vocabulary is the author's, not an
// enum's -- the policy governs whatever kinds the author names, and can be
// authored in memory.md's `## Evolution` section (see EvolutionPolicyFromBody).

// EvolutionDeniedError is returned when a proposed self-modification is refused
// -- by a missing policy, a prohibited or unlisted kind, or an unmet
// requirement (no explanation, no sandbox, no rollback, no or failed
// evaluation). Like a violated Policy or a tenant boundary it is a governance
// refusal, not a fault, and carries the kind and the reason.
type EvolutionDeniedError struct {
	Kind   string
	Reason string
}

func (e *EvolutionDeniedError) Error() string {
	return fmt.Sprintf("evolution denied for %q: %s", e.Kind, e.Reason)
}

// defaultProtectedCore is the core the runtime may never rewrite: the scheduler
// kernel above all, because a kernel that could edit its own scheduling and
// gate-walking loop could edit away the very gates every other change passes
// through. An absolute floor -- no policy, legitimacy verdict, or human
// approval waives it.
var defaultProtectedCore = []string{"kernel.go"}

// targetsProtectedCore returns the protected-core file a change would alter, or
// "" when none. A change names its target in payload["target"] (a source path);
// the sandbox-confined path a Coder writes to (payload["relpath"]) is not a
// source edit, so it is never matched here. Matching is by basename, so any
// path ending in a protected file is caught.
func targetsProtectedCore(change EvolutionChange, protected []string) string {
	target, _ := change.Payload["target"].(string)
	if strings.TrimSpace(target) == "" {
		return ""
	}
	base := filepath.Base(target)
	for _, name := range protected {
		if filepath.Base(name) == base {
			return target
		}
	}
	return ""
}

// EvolutionChange is one proposed self-modification: what kind of change it is,
// what it touches, and the explanation that must accompany it when the policy
// requires one. The Payload carries whatever the appliers need (a new prompt,
// generated source, a strategy delta) -- opaque to the gate, which judges the
// kind and the requirements, never the content.
type EvolutionChange struct {
	Kind        string
	Name        string
	Description string
	Explanation string
	Payload     map[string]any
}

// Label is a short name for the trail: "name (kind)", or just the kind.
func (c EvolutionChange) Label() string {
	if c.Name != "" {
		return fmt.Sprintf("%s (%s)", c.Name, c.Kind)
	}
	return c.Kind
}

// EvolutionPolicy declares which kinds of self-modification a runtime may make,
// which it may never make, and what every permitted change must carry.
// Default-deny: a kind neither listed nor allowed is refused, and a prohibited
// kind is refused even when the allow-list also names it.
//
// Build one with NewEvolutionPolicy so the four requirements default to the
// safe posture (on); a bare struct literal leaves them at Go's zero value
// (off), which is deliberately not the default an author gets from prose.
type EvolutionPolicy struct {
	AllowedChanges          []string
	ProhibitedChanges       []string
	RequireSandbox          bool
	RequireEvaluation       bool
	RequireExplanation      bool
	RequireHumanApprovalFor []string
	RollbackRequired        bool
}

// NewEvolutionPolicy builds a policy with the four requirements on -- the safe
// posture the Python package defaults to and prose authoring preserves. Set the
// allowed/prohibited/approval lists on the returned value.
func NewEvolutionPolicy() *EvolutionPolicy {
	return &EvolutionPolicy{
		RequireSandbox:     true,
		RequireEvaluation:  true,
		RequireExplanation: true,
		RollbackRequired:   true,
	}
}

// Refusal returns why this kind of change is refused, or "" when it is allowed.
// The prohibition always wins over the allow-list.
func (p *EvolutionPolicy) Refusal(kind string) string {
	key := Normalize(kind)
	for _, prohibited := range p.ProhibitedChanges {
		if Normalize(prohibited) == key {
			return fmt.Sprintf("%q is a prohibited change -- the prohibition always wins, even over the allow-list", kind)
		}
	}
	for _, allowed := range p.AllowedChanges {
		if Normalize(allowed) == key {
			return ""
		}
	}
	return fmt.Sprintf("%q is not among the allowed changes -- evolution is default-deny, an unlisted kind is refused", kind)
}

// Permits reports whether this kind of change is allowed.
func (p *EvolutionPolicy) Permits(kind string) bool { return p.Refusal(kind) == "" }

// NeedsApproval reports whether this kind of change needs a human verdict
// before it may apply -- the model never waives its own gate.
func (p *EvolutionPolicy) NeedsApproval(kind string) bool {
	key := Normalize(kind)
	for _, gated := range p.RequireHumanApprovalFor {
		if Normalize(gated) == key {
			return true
		}
	}
	return false
}

// Describe renders one reviewable line for the trail: the fences this policy
// sets.
func (p *EvolutionPolicy) Describe() string {
	var requirements []string
	for _, r := range []struct {
		name     string
		required bool
	}{
		{"sandbox", p.RequireSandbox},
		{"evaluation", p.RequireEvaluation},
		{"explanation", p.RequireExplanation},
		{"rollback", p.RollbackRequired},
	} {
		if r.required {
			requirements = append(requirements, r.name)
		}
	}
	parts := []string{
		"allowed: " + joinOr(p.AllowedChanges, "(none)"),
		"prohibited: " + joinOr(p.ProhibitedChanges, "(none)"),
		"requires: " + joinOr(requirements, "(nothing)"),
	}
	if len(p.RequireHumanApprovalFor) > 0 {
		parts = append(parts, "human approval for: "+strings.Join(p.RequireHumanApprovalFor, ", "))
	}
	return strings.Join(parts, "; ")
}

func joinOr(values []string, empty string) string {
	if len(values) == 0 {
		return empty
	}
	return strings.Join(values, ", ")
}

// evolutionDisabledRe matches explicit off language in an `## Evolution`
// section. The general disabled vocabulary is deliberately not used here,
// because a healthy Evolution section legitimately says "prohibited" and
// "never" about individual kinds.
var evolutionDisabledRe = regexp.MustCompile(
	`(?i)\bevolution\s+is\s+(disabled|off|forbidden)\b|\b(do not|don't|never)\s+evolve\b|\bno\s+evolution\b`)

// evolutionDisabled reports whether the prose explicitly turns evolution off.
func evolutionDisabled(prose string) bool { return evolutionDisabledRe.MatchString(prose) }

// EvolutionPolicyFromMarkdown reads an `## Evolution` section out of memory.md,
// returning nil when the document declares no such section, or the section
// explicitly disables evolution ("evolution is disabled", "never evolve", "no
// evolution") -- an unauthored or off stack refuses every proposed change.
func EvolutionPolicyFromMarkdown(text string) *EvolutionPolicy {
	section := ParseDocument(text).SectionNamed("Evolution")
	if section == nil {
		return nil
	}
	body := section.StructuredBody()
	if evolutionDisabled(body.Prose) {
		return nil
	}
	return EvolutionPolicyFromBody(body)
}

// EvolutionPolicyFromBody reads a policy out of an `## Evolution` section's
// prose and bullets. Kind lists ride "Key: value" lines ("Allowed: skill
// prompt, ...", "Prohibited: ...", "Approval required: ..."); the four
// requirements default on -- the safe posture -- and only explicit relaxing
// language in the prose ("no sandbox needed", "skip the evaluation", "rollback
// is optional") turns one off.
func EvolutionPolicyFromBody(body Body) *EvolutionPolicy {
	policy := NewEvolutionPolicy()
	lines := append([]string{}, body.Bullets...)
	lines = append(lines, strings.Split(body.Prose, "\n")...)
	for _, line := range lines {
		if !strings.Contains(line, ":") {
			continue
		}
		label, values, _ := strings.Cut(line, ":")
		var kinds []string
		for _, item := range strings.FieldsFunc(values, func(r rune) bool { return r == ',' || r == ';' }) {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				kinds = append(kinds, trimmed)
			}
		}
		key := Normalize(label)
		switch {
		case containsAny(key, "prohibit", "forbid", "never"):
			policy.ProhibitedChanges = append(policy.ProhibitedChanges, kinds...)
		case containsAny(key, "approval", "approve", "human"):
			policy.RequireHumanApprovalFor = append(policy.RequireHumanApprovalFor, kinds...)
		case containsAny(key, "allow", "permit"):
			policy.AllowedChanges = append(policy.AllowedChanges, kinds...)
		}
	}
	text := strings.ToLower(body.Prose + "\n" + strings.Join(body.Bullets, "\n"))
	policy.RequireSandbox = stillRequired(text, "sandbox")
	policy.RequireEvaluation = stillRequired(text, "evaluat")
	policy.RequireExplanation = stillRequired(text, "explanation", "explain")
	policy.RollbackRequired = stillRequired(text, "rollback", "roll back")
	return policy
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

var evolutionRelaxing = []string{"no ", "not required", "not needed", "optional", "skip", "without"}

// stillRequired reports true unless a sentence naming the requirement carries
// explicit relaxing language -- the default is the safe posture, and only the
// author saying so turns a requirement off.
func stillRequired(text string, keywords ...string) bool {
	for _, sentence := range strings.Split(strings.ReplaceAll(text, ";", "."), ".") {
		if containsAny(sentence, keywords...) && containsAny(sentence, evolutionRelaxing...) {
			return false
		}
	}
	return true
}

// LegitimacyJudge judges whether a machine-created change is fit to exist --
// explained, constitutionally compatible, coherent -- before it is applied. It
// is the seam the concrete AAWDFC LegitimacyGate (evolution_loop.go) fills; bind
// one on Runtime.LegitimacyGate. Nil leaves the evolution loop unchanged.
type LegitimacyJudge interface {
	Judge(change EvolutionChange, rt *Runtime) (legitimate bool, reason string)
}

// EnableEvolution turns on governed self-modification under policy, recording
// the fences it sets on the audit spine. Until it is called, every proposed
// change is refused (default-deny). A nil policy is a no-op. Returns the runtime
// for chaining.
func (r *Runtime) EnableEvolution(policy *EvolutionPolicy) *Runtime {
	if policy == nil {
		return r
	}
	r.EvolutionPolicy = policy
	if r.ReasoningLog != nil {
		r.ReasoningLog.Record(Record{
			Stage:  "evolution",
			Inputs: map[string]any{"policy": policy.Describe()},
			Output: "evolution enabled -- " + policy.Describe(),
		})
	}
	return r
}

// Evolve proposes one self-modification through the runtime's Evolver -- the
// convenience form of Evolver{}.Propose(r, ...). rollback and evaluate may be
// nil when the policy does not require them; approval carries a human's verdict
// for a change an approval-gated kind previously parked.
func (r *Runtime) Evolve(
	change EvolutionChange,
	apply func() error,
	rollback func() error,
	approval *ApprovalVerdict,
	evaluate func() (passed bool, err error),
) (string, error) {
	return Evolver{}.Propose(r, change, apply, rollback, approval, evaluate)
}

// Evolver is the gate every proposed self-modification walks through: the
// policy judges the kind, code enforces the requirements in order, and every
// refusal, park and promotion is an `evolution` trail record. Standalone, like
// the Optimizer and the Acquirer -- not a per-cycle pipeline stage.
type Evolver struct{}

// Propose walks one proposed change through the policy's gates: the protected
// core floor, kind allowed, explanation present, human approval where the
// policy demands one, a sandbox to trial in, a rollback in hand, an evaluation
// to pass, and the legitimacy gate. Only then does apply run; then evaluate
// judges the changed runtime, and a failed evaluation (or a crashed apply)
// rolls the change back. It returns the promotion note; every refusal returns
// an *EvolutionDeniedError (or parks as *ApprovalRequiredError), on the record
// either way.
//
// rollback and evaluate may be nil when the policy does not require them;
// approval carries a human's verdict for a change an approval-gated kind
// previously parked.
func (Evolver) Propose(
	rt *Runtime,
	change EvolutionChange,
	apply func() error,
	rollback func() error,
	approval *ApprovalVerdict,
	evaluate func() (passed bool, err error),
) (string, error) {
	// The absolute floor, before any policy or gate: the kernel may alter any
	// part of its own code except the protected core. No approval, legitimacy
	// verdict, or policy waives this -- a change that could edit the
	// gate-walking loop itself is refused outright.
	protected := rt.ProtectedPaths
	if len(protected) == 0 {
		protected = defaultProtectedCore
	}
	if core := targetsProtectedCore(change, protected); core != "" {
		return "", denyEvolution(rt, change, fmt.Sprintf(
			"%q is protected core -- the kernel never rewrites its own scheduler/gate; "+
				"self-modification may alter any other module, never this one", core))
	}

	policy := rt.EvolutionPolicy
	if policy == nil {
		return "", denyEvolution(rt, change,
			"evolution is not enabled on this runtime -- call EnableEvolution with an EvolutionPolicy first")
	}

	if refusal := policy.Refusal(change.Kind); refusal != "" {
		return "", denyEvolution(rt, change, refusal)
	}

	if policy.RequireExplanation && strings.TrimSpace(change.Explanation) == "" {
		return "", denyEvolution(rt, change, "the policy requires an explanation and the change carries none")
	}

	approver := ""
	if policy.NeedsApproval(change.Kind) {
		if approval == nil {
			gate := &Policy{
				Name:             "Evolution approval: " + change.Label(),
				Statement:        fmt.Sprintf("A human must approve every %q change before it applies.", change.Kind),
				ApprovalRequired: true,
			}
			recordEvolution(rt, change, fmt.Sprintf("PENDING -- human approval required for %q changes", change.Kind))
			return "", &ApprovalRequiredError{Policies: []*Policy{gate}}
		}
		if approval.Verdict == nil || !*approval.Verdict {
			verdict := "unreadable"
			if approval.Verdict != nil { // non-nil and false
				verdict = "rejected"
			}
			return "", denyEvolution(rt, change, fmt.Sprintf(
				"the human verdict was %s -- only an approved verdict releases the gate", verdict))
		}
		approver = approval.Approver
	}

	if policy.RequireSandbox && rt.Sandbox == nil {
		return "", denyEvolution(rt, change, "the policy requires a sandbox trial and no Sandbox confines this runtime")
	}

	if policy.RollbackRequired && rollback == nil {
		return "", denyEvolution(rt, change,
			"the policy requires a rollback and none was provided -- no change may be a one-way door")
	}

	if policy.RequireEvaluation && evaluate == nil {
		return "", denyEvolution(rt, change,
			"the policy requires an evaluation and none was provided -- an unevaluated change is never promoted")
	}

	// AAWDFC legitimacy gate: a machine-created change must be judged fit to
	// exist before it is applied. Absent, the loop is unchanged.
	if rt.LegitimacyGate != nil {
		legitimate, reason := rt.LegitimacyGate.Judge(change, rt)
		if !legitimate {
			return "", denyEvolution(rt, change, "AAWDFC judged the change illegitimate -- "+reason)
		}
	}

	if err := apply(); err != nil {
		note := fmt.Sprintf("FAILED -- apply raised %v", err)
		if rollback != nil {
			rollback()
			note += "; rolled back"
		}
		recordEvolution(rt, change, note)
		return "", err
	}

	if policy.RequireEvaluation {
		passed, err := evaluate()
		if err != nil {
			if rollback != nil {
				rollback()
			}
			recordEvolution(rt, change, fmt.Sprintf("FAILED -- evaluation raised %v; rolled back", err))
			return "", err
		}
		if !passed {
			if rollback != nil {
				rollback()
			}
			return "", denyEvolution(rt, change, "the evaluation failed -- the change was rolled back, not promoted")
		}
	}

	note := fmt.Sprintf("promoted %q", change.Label())
	if approver != "" {
		note += ", approved by " + approver
	}
	if policy.RequireEvaluation {
		note += ", evaluation passed"
	}
	recordEvolution(rt, change, note)
	return note, nil
}

// denyEvolution records the refusal and returns the typed error.
func denyEvolution(rt *Runtime, change EvolutionChange, reason string) error {
	recordEvolution(rt, change, "DENIED -- "+reason)
	return &EvolutionDeniedError{Kind: change.Kind, Reason: reason}
}

// recordEvolution lands one evolution step on the runtime's audit spine.
func recordEvolution(rt *Runtime, change EvolutionChange, output string) {
	if rt == nil || rt.ReasoningLog == nil {
		return
	}
	rt.ReasoningLog.Record(Record{
		Stage: "evolution",
		Inputs: map[string]any{
			"kind":        change.Kind,
			"name":        change.Name,
			"description": change.Description,
			"explanation": change.Explanation,
		},
		Output: output,
	})
}
