package ear

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Policy is governance mapped onto one or more processes. Its statement is
// plain English an LLM judges against the intent's context; the optional
// FallbackExpression (a short boolean/arithmetic expression over the same
// context, safely evaluated) enforces it deterministically when no model is
// configured, so governance never silently passes through.
type Policy struct {
	Name               string
	Statement          string
	FallbackExpression string
	ApprovalRequired   bool
	Approvers          []string
	Escalation         string
	EscalationDays     *float64

	// Strict makes this policy refuse to pass on anything it could not
	// actually judge. By default a fallback expression naming a fact the
	// intent does not carry reads as "not applicable" -- the right default
	// for a policy that genuinely governs only some intents, but silence
	// when the name was simply mistyped. A Strict policy fails closed in
	// that case instead: it is the declaration an author makes when the
	// policy must govern every intent it is mapped onto.
	Strict bool

	// Gate, when non-nil, is a custom judgment for this policy -- the Go analog
	// of subclassing Policy.judge in the Python package. govern calls it in
	// place of the runtime's PolicyJudge, passing that judge in so the Gate can
	// delegate the model-judged part of its decision (an authority envelope,
	// say, judging scope and tier above a deterministic, non-waivable floor).
	//
	// It must treat the context map as read-only -- policies are judged
	// concurrently over one shared context, so a Gate that needs to enrich the
	// context judges over a copy.
	Gate PolicyGate `json:"-"`
}

// PolicyGate is a policy's own judgment: it receives the runtime's PolicyJudge
// (to delegate any model-judged sub-decision), the policy, and the shared
// read-only context, and returns whether the policy is satisfied.
type PolicyGate func(ctx context.Context, base PolicyJudge, policy *Policy, context map[string]any) (complies bool, rationale string, err error)

// ApproverAllowed reports whether approver may waive this gate. With no
// declared allow-list anyone may; otherwise only a listed name/address,
// matched case- and punctuation-insensitively.
func (p *Policy) ApproverAllowed(approver string) bool {
	if len(p.Approvers) == 0 {
		return true
	}
	want := Normalize(approver)
	for _, allowed := range p.Approvers {
		if Normalize(allowed) == want {
			return true
		}
	}
	return false
}

// Judge judges the policy against the context and returns (complies,
// rationale). This is the deterministic path: it evaluates the fallback
// expression, and is what DeterministicJudge runs when no model is bound (an
// LMJudge judges the plain-English Statement instead and delegates here only
// for a statement-less policy).
//
// Three outcomes are deliberately distinguished, because conflating them is
// how governance passes silently:
//
//   - A policy with no fallback expression cannot be judged deterministically
//     at all. It is *unenforced*, not compliant -- Enforceable reports this
//     before a cycle runs and govern records it as UNENFORCED on the trail.
//   - A fallback naming a fact the intent does not carry is *not applicable*,
//     the honest reading of a policy that governs only some intents. A Strict
//     policy fails closed here instead, so a mistyped name cannot read as a
//     pass.
//   - A fallback that does not parse, or that the grammar refuses, is an
//     authoring fault and always fails closed. An expression nobody can
//     evaluate is never evidence of compliance.
func (p *Policy) Judge(context map[string]any) (bool, string) {
	if p.FallbackExpression == "" {
		return true, "no model active and no fallback expression -- policy unenforced, not judged"
	}
	value, err := SafeEval(p.FallbackExpression, context)
	if err != nil {
		var missing *MissingVariableError
		if errors.As(err, &missing) {
			if p.Strict {
				return false, fmt.Sprintf(
					"strict policy could not be judged: %s -- the intent must carry %s",
					missing.Error(), strings.Join(p.DependsOn(), ", "))
			}
			return true, "not applicable to this intent: " + missing.Error()
		}
		// A malformed expression is an authoring fault, never a pass.
		return false, "fallback expression could not be evaluated: " + err.Error()
	}
	complies := truthy(value)
	return complies, fmt.Sprintf("fallback expression '%s' evaluated to %v", p.FallbackExpression, complies)
}

// DependsOn lists the context facts this policy's fallback expression reads,
// in order of first appearance. It is lexical and never evaluates, so an
// author (or `ear inspect`) can see exactly which facts an intent must carry
// for the policy to be enforceable.
func (p *Policy) DependsOn() []string {
	if p.FallbackExpression == "" {
		return nil
	}
	names, err := ExpressionNames(p.FallbackExpression)
	if err != nil {
		return nil
	}
	return names
}

// Enforceable reports whether this policy can actually be judged, and why not
// when it cannot. It is enforceable when it carries its own Gate, when it
// declares a fallback expression, or when it states something and the runtime
// has a judge that reads statements. Anything else passes governance without
// anyone having judged it -- which govern records as UNENFORCED rather than as
// compliance.
//
// judgesStatements is the caller's answer to "is there a judge here that reads
// plain English?" -- true when a model is bound, or when a custom PolicyJudge
// has replaced the deterministic default.
func (p *Policy) Enforceable(judgesStatements bool) (bool, string) {
	// A Gate is the policy's own judgment (an authority envelope, say). It
	// needs neither a statement nor an expression to be real governance.
	if p.Gate != nil {
		return true, ""
	}
	if p.FallbackExpression != "" {
		return true, ""
	}
	if judgesStatements && p.Statement != "" {
		return true, ""
	}
	switch {
	case p.Statement == "":
		return false, "the policy states nothing and declares no Fallback expression"
	default:
		return false, "no judge is bound to read its statement and it declares no Fallback expression"
	}
}

// Evaluate returns true when the policy is satisfied (or not applicable).
func (p *Policy) Evaluate(context map[string]any) bool {
	complies, _ := p.Judge(context)
	return complies
}

// ToMarkdown renders this policy the way policy.md stacks one.
func (p *Policy) ToMarkdown() string {
	lines := []string{"## " + p.Name, ""}
	if p.FallbackExpression != "" {
		lines = append(lines, "Fallback: "+p.FallbackExpression)
	}
	if p.Strict {
		lines = append(lines, "Strict: true")
	}
	if p.ApprovalRequired {
		lines = append(lines, "Approval: required")
	}
	if len(p.Approvers) > 0 {
		lines = append(lines, "Approvers: "+strings.Join(p.Approvers, ", "))
	}
	if p.Escalation != "" {
		lines = append(lines, "Escalate: "+p.Escalation)
	}
	lines = append(lines, "")
	if p.Statement != "" {
		lines = append(lines, p.Statement)
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

// UnenforceablePolicy names a policy the runtime cannot actually judge, and
// why. It is the answer to the question an audit asks first: which governance
// is decorative?
type UnenforceablePolicy struct {
	Policy *Policy
	Scope  string // "runtime", "tool", or the workflow's name
	Reason string
}

// UnenforceablePolicies reports every policy stacked onto this runtime -- at
// runtime, tool and workflow scope -- that could not be judged if a cycle ran
// now. A policy with no fallback expression and no bound model to read its
// statement passes governance without anyone having judged it; this names
// those before they are relied on, rather than after.
func (r *Runtime) UnenforceablePolicies() []UnenforceablePolicy {
	modelBound := r.judgesStatements()
	var out []UnenforceablePolicy
	seen := map[*Policy]bool{}
	check := func(policy *Policy, scope string) {
		if policy == nil || seen[policy] {
			return
		}
		seen[policy] = true
		if ok, why := policy.Enforceable(modelBound); !ok {
			out = append(out, UnenforceablePolicy{Policy: policy, Scope: scope, Reason: why})
		}
	}
	for _, policy := range r.Policies {
		check(policy, "runtime")
	}
	for _, policy := range r.ToolPolicies {
		check(policy, "tool")
	}
	for _, process := range r.Processes {
		for _, workflow := range process.Workflows {
			for _, policy := range workflow.Policies {
				check(policy, workflow.Name)
			}
		}
	}
	return out
}

// judgesStatements reports whether this runtime has a judge that can read a
// policy's plain-English statement: a bound model, or a custom PolicyJudge
// installed in place of the deterministic expression evaluator.
func (r *Runtime) judgesStatements() bool {
	if r.LM != nil {
		return true
	}
	if r.PolicyJudge == nil {
		return false
	}
	_, deterministic := r.PolicyJudge.(DeterministicJudge)
	return !deterministic
}
