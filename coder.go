package ear

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// Coder -- the runtime writes code for itself, at runtime, safely.
//
// After the model reasons, it can author a new capability as code and, once the
// code clears every gate, bind it so later cycles have a tool they did not have
// before. This is the sharpest edge in the whole framework, so the design holds
// one invariant absolutely:
//
//	**Model-authored code never runs in the runtime's own process.**
//
// The runtime only ever *parses* the code (via python3's ast.parse, which does
// not execute it) to reject what is malformed or reaches for dynamic execution.
// Every actual execution -- the trial that proves the code, and every later
// invocation of the bound tool -- happens as a **subprocess inside the
// runtime's Sandbox**: a confined filesystem, a wall-clock timeout, and an
// environment stripped of ambient secrets. There is no eval-of-model-text
// anywhere in this file. Self-coding is therefore self-*extension*, never
// self-*injection*.
//
// The path a piece of authored code walks:
//
//  1. Author -- the model writes a small stdlib-only Python script to a fixed IO
//     contract (read JSON args from argv[1], print one JSON result). Authoring
//     is judgment: offline, the Coder refuses rather than fabricate code.
//  2. Validate -- a deterministic floor: the script must parse and must not use
//     exec/eval/compile/__import__. Parsing runs no code.
//  3. Trial -- the script is written into the Sandbox and *run there* against
//     the author's sample input; it must exit cleanly and produce the expected
//     output.
//  4. Install -- the change walks the Evolver: the EvolutionPolicy must allow
//     the code_capability kind, a beyond-suspicion review must clear it, a
//     Sandbox must confine it, the trial is the evaluation, and a rollback
//     removes the file and unbinds the tool. Only a change that clears all of
//     that is bound.
//  5. Bind -- a BoundTool whose handler runs the sandboxed script as a
//     subprocess. Later cycles call it like any other tool, on the trail.

// CodeKind is the EvolutionChange kind a self-authored capability walks the gate
// under.
const CodeKind = "code_capability"

// codeValidatorScript is the fixed, trusted Python that validates authored code
// without running it: it reads the source on stdin, parses it (ast.parse
// executes nothing), and reports the first refused construct it finds. The
// authored code is only ever *parsed* by this, never executed.
//
// The floor is a denylist, and denylists are floors -- not proofs. It refuses
// the four ways Python runs a string as code, the modules that execute,
// deserialise or reach the network, the os calls that spawn a process, and the
// dunder chain that walks from any object back to the interpreter's builtins.
// What clears it is still reviewed by the model beyond suspicion, still trialled
// only inside the Sandbox, and still admitted only through the Evolver gate.
// Since the Sandbox is a containment convention rather than a jail, this floor
// is the part that has to be conservative.
const codeValidatorScript = `
import ast, sys

# Modules that execute code, spawn processes, deserialise into objects, load
# code dynamically, or open the network. A capability authored for a confined
# sandbox needs none of them.
DENIED_MODULES = {
    "subprocess", "ctypes", "cffi", "importlib", "imp", "runpy", "builtins",
    "__builtin__", "pty", "tty", "fcntl", "signal", "resource", "gc", "atexit",
    "multiprocessing", "concurrent", "threading", "asyncio", "sched",
    "pickle", "cPickle", "marshal", "shelve", "dill", "copyreg",
    "socket", "ssl", "select", "selectors", "asyncore", "asynchat",
    "urllib", "urllib2", "urllib3", "http", "httplib", "requests", "httpx",
    "ftplib", "smtplib", "poplib", "imaplib", "telnetlib", "nntplib", "xmlrpc",
    "webbrowser", "site", "sysconfig", "distutils", "setuptools", "pip",
    "platform", "pwd", "grp", "spwd", "crypt",
}

# Builtins that turn data into running code, or hand back the namespaces from
# which anything can be reached by name.
DENIED_CALLS = {
    "exec", "eval", "compile", "__import__",
    "getattr", "setattr", "delattr", "globals", "locals", "vars",
    "breakpoint",
}
# open() is deliberately NOT denied: a capability confined to the sandbox
# legitimately reads and writes files there, and confinement is the Sandbox's
# job, not this floor's.

# os is allowed -- a sandboxed capability legitimately reads and writes files --
# but not the members of it that start a process or replace this one.
DENIED_OS_MEMBERS = ("system", "popen", "exec", "spawn", "fork", "kill", "abort", "putenv", "chroot")

# The attribute chain that walks from any object to the interpreter itself.
DENIED_ATTRS = {
    "__globals__", "__builtins__", "__subclasses__", "__bases__", "__mro__",
    "__code__", "__class__", "__dict__", "__getattribute__", "__reduce__",
    "__reduce_ex__", "__loader__", "__spec__", "__self__", "__func__",
}


def refuse(kind, detail):
    print("FORBIDDEN:" + kind + ":" + detail)
    sys.exit(0)


def root_module(name):
    return (name or "").split(".")[0]


source = sys.stdin.read()
try:
    tree = ast.parse(source)
except SyntaxError as error:
    print("PARSE:" + str(error))
    sys.exit(0)

for node in ast.walk(tree):
    if isinstance(node, ast.Import):
        for alias in node.names:
            if root_module(alias.name) in DENIED_MODULES:
                refuse("import", alias.name)
    elif isinstance(node, ast.ImportFrom):
        if node.level:
            refuse("import", "a relative import")
        if root_module(node.module) in DENIED_MODULES:
            refuse("import", node.module)
    elif isinstance(node, ast.Call):
        if isinstance(node.func, ast.Name) and node.func.id in DENIED_CALLS:
            refuse("call", node.func.id)
        if isinstance(node.func, ast.Attribute):
            owner = node.func.value
            if isinstance(owner, ast.Name) and owner.id == "os":
                for member in DENIED_OS_MEMBERS:
                    if node.func.attr.startswith(member):
                        refuse("call", "os." + node.func.attr)
            if node.func.attr in ("import_module", "load_module", "find_module", "system", "popen"):
                refuse("call", node.func.attr)
    elif isinstance(node, ast.Attribute):
        if node.attr in DENIED_ATTRS:
            refuse("attribute", node.attr)

print("OK")
`

// CodeCapability is one capability authored as code: its name, what it does, the
// Python script, and the sample the trial proves it against.
type CodeCapability struct {
	Name        string
	Description string
	Source      string
	SampleInput string
	Expected    string
	Explanation string
}

// Slug folds the capability name into a safe file component.
func (c CodeCapability) Slug() string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(c.Name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	slug := strings.Trim(b.String(), "_")
	if slug == "" {
		return "capability"
	}
	return slug
}

// Relpath is where the script lives inside the sandbox.
func (c CodeCapability) Relpath() string { return ".ear/coded/" + c.Slug() + ".py" }

// CodeReview is the verdict of the beyond-suspicion review: whether the code is
// safe to trust, any suspicion that gives pause, and the basis of the ruling.
type CodeReview struct {
	Reasonable bool
	Suspicion  string
	Rationale  string
	Basis      string
}

// TrialResult is a sandboxed trial's outcome: whether it passed, and the raw
// SandboxResult behind that.
type TrialResult struct {
	Passed bool
	Result SandboxResult
}

// Coder is the runtime's own code author. Standalone, like the Evolver -- not a
// per-cycle stage. Install is the one entry point that materializes and binds;
// everything before it is proposal.
//
// RequireReview (on when built with NewCoder) demands that a model judge the
// authored code safe beyond any reasonable suspicion before it is installed. It
// is fail-closed: with no model bound, a self-authored capability is refused --
// code the runtime wrote for itself is not trusted on a deterministic floor,
// because "beyond suspicion" is a judgment nothing deterministic can stand in
// for. The zero value (Coder{}) skips the review -- an explicit opt-out for
// hand-written capabilities in tests and trusted callers.
type Coder struct {
	RequireReview bool
}

// NewCoder builds a Coder with the beyond-suspicion review on -- the safe
// default.
func NewCoder() *Coder { return &Coder{RequireReview: true} }

// Author has the model write a capability to spec. Authoring is judgment: with
// no model bound the Coder refuses -- it never fabricates code from a template.
// Returns nil on refusal, recorded on the trail.
func (Coder) Author(ctx context.Context, rt *Runtime, spec string) (*CodeCapability, error) {
	if rt.LM == nil {
		recordCoder(rt, "", spec, "REFUSED to author -- writing code is judgment, and no model is bound")
		return nil, nil
	}
	out, err := AuthorCode.Run(ctx, rt.LM, AuthorCodeIn{Spec: spec})
	if err != nil {
		return nil, err
	}
	capability := &CodeCapability{
		Name:        orDefault(out.Name, "capability"),
		Description: orDefault(out.Description, firstChars(spec, 80)),
		Source:      out.Code,
		SampleInput: orDefault(out.SampleInput, "{}"),
		Expected:    out.Expected,
		Explanation: "Authored by the runtime to spec: " + spec,
	}
	recordCoder(rt, capability.Name, spec,
		fmt.Sprintf("authored %q (%d chars)", capability.Name, len(capability.Source)))
	return capability, nil
}

// Validate is the deterministic floor: the script must parse and must not run
// code dynamically. Parsing executes nothing -- python3's ast.parse builds a
// tree, it does not run the module.
func (Coder) Validate(capability CodeCapability) (bool, string) {
	source := strings.TrimSpace(capability.Source)
	if source == "" {
		return false, "no code to validate"
	}
	reason, err := validatePythonSource(source)
	if err != nil {
		return false, "the authored code could not be validated: " + err.Error()
	}
	if reason != "" {
		return false, reason
	}
	return true, "parses and uses no dynamic execution"
}

// validatePythonSource parses the source with python3's ast (which runs no
// code) and reports a syntax error or a forbidden dynamic-execution call, or ""
// when the code is clean.
func validatePythonSource(source string) (string, error) {
	python, err := exec.LookPath("python3")
	if err != nil {
		return "", fmt.Errorf("python3 is required to validate self-authored code: %w", err)
	}
	cmd := exec.Command(python, "-c", codeValidatorScript)
	cmd.Stdin = strings.NewReader(source)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	line := strings.TrimSpace(out.String())
	switch {
	case line == "OK":
		return "", nil
	case strings.HasPrefix(line, "PARSE:"):
		return "the authored code does not parse: " + strings.TrimSpace(strings.TrimPrefix(line, "PARSE:")), nil
	case strings.HasPrefix(line, "FORBIDDEN:"):
		kind, detail, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "FORBIDDEN:")), ":")
		switch kind {
		case "import":
			return fmt.Sprintf("the authored code imports '%s' -- a capability confined to the sandbox may not execute, deserialise or reach the network", detail), nil
		case "attribute":
			return fmt.Sprintf("the authored code reads '%s' -- the interpreter's own internals are out of reach", detail), nil
		default:
			return fmt.Sprintf("the authored code calls '%s(...)' -- dynamic code execution is refused", detail), nil
		}
	default:
		return "the authored code could not be validated", nil
	}
}

// Review judges the authored code safe beyond any reasonable suspicion. The
// model reviews it against its stated purpose (JudgeCodeReasonable); approval is
// withheld on any suspicion. Fail-closed: with no model bound, the review does
// not pass -- self-authored code is never certified beyond suspicion by a
// deterministic stand-in.
func (Coder) Review(ctx context.Context, rt *Runtime, capability CodeCapability) CodeReview {
	var verdict CodeReview
	if rt.LM == nil {
		verdict = CodeReview{
			Reasonable: false,
			Suspicion:  "no reviewer bound",
			Rationale:  "a self-authored capability cannot be certified beyond suspicion without a model reviewer",
			Basis:      "fail-closed floor (no model)",
		}
	} else {
		out, err := JudgeCodeReasonable.Run(ctx, rt.LM, JudgeCodeIn{
			Purpose: orDefault(capability.Description, capability.Name),
			Code:    capability.Source,
		})
		if err != nil {
			verdict = CodeReview{Reasonable: false, Suspicion: "review failed: " + err.Error(),
				Rationale: "the reviewer could not be consulted", Basis: "fail-closed floor (reviewer error)"}
		} else {
			verdict = CodeReview{
				Reasonable: out.Reasonable,
				Suspicion:  orDefault(out.Suspicion, "none"),
				Rationale:  orDefault(out.Rationale, "reviewed by the model"),
				Basis:      "judged by the model",
			}
		}
	}
	output := "WITHHELD -- not beyond suspicion"
	if verdict.Reasonable {
		output = "CLEARED beyond suspicion"
	}
	if rt.ReasoningLog != nil {
		rt.ReasoningLog.Record(Record{
			Stage:     "code_review",
			Inputs:    map[string]any{"name": capability.Name, "suspicion": verdict.Suspicion, "basis": verdict.Basis},
			Output:    output,
			Rationale: verdict.Rationale,
		})
	}
	return verdict
}

// Trial writes the script into the Sandbox and runs it *there* against the
// author's sample input -- never in this process. It returns a TrialResult whose
// Passed is true on a clean exit with the expected substring present.
func (Coder) Trial(rt *Runtime, capability CodeCapability) (TrialResult, error) {
	sandbox, err := coderSandbox(rt)
	if err != nil {
		return TrialResult{}, err
	}
	if _, err := sandbox.WriteText(capability.Relpath(), capability.Source); err != nil {
		return TrialResult{}, err
	}
	outcome := sandbox.RunArgv([]string{"python3", capability.Relpath(), orDefault(capability.SampleInput, "{}")})
	passed := outcome.ReturnCode == 0 && (capability.Expected == "" || strings.Contains(outcome.Stdout, capability.Expected))
	recordCoder(rt, capability.Name,
		fmt.Sprintf("sample=%s", orDefault(capability.SampleInput, "{}")),
		fmt.Sprintf("trial %s (exit %d)", passedLabel(passed), outcome.ReturnCode))
	return TrialResult{Passed: passed, Result: outcome}, nil
}

// Install materializes and binds the capability -- but only through every gate.
// The validation floor runs first; then the beyond-suspicion review (fail-closed
// offline); then a Sandbox is required; then the Evolver walks the change (kind
// allowed, legitimacy, approval, sandbox, evaluation=trial, rollback). On
// promotion the tool is bound, running only in the Sandbox. Returns the
// promotion note; refusals return an error (an *EvolutionDeniedError from the
// gate, or a sandbox/validation error), on the record.
func (c Coder) Install(ctx context.Context, rt *Runtime, capability CodeCapability, approval *ApprovalVerdict) (string, error) {
	if ok, reason := c.Validate(capability); !ok {
		recordCoder(rt, capability.Name, "", "REFUSED -- "+reason)
		return "", &EvolutionDeniedError{Kind: CodeKind, Reason: reason}
	}

	// Beyond-suspicion review: a model must judge the code safe before it is
	// installed (fail-closed offline). This is the gate that makes self-authored
	// code trustworthy, not merely well-formed.
	if c.RequireReview {
		verdict := c.Review(ctx, rt, capability)
		if !verdict.Reasonable {
			return "", &EvolutionDeniedError{Kind: CodeKind,
				Reason: fmt.Sprintf("code review withheld approval -- %s: %s", verdict.Suspicion, verdict.Rationale)}
		}
	}

	// A Sandbox is non-negotiable here, above whatever the policy says: no
	// self-authored code is materialized or run without one.
	if _, err := coderSandbox(rt); err != nil {
		return "", err
	}

	change := EvolutionChange{
		Kind:        CodeKind,
		Name:        capability.Name,
		Description: capability.Description,
		Explanation: orDefault(capability.Explanation, "Self-authored capability: "+capability.Description),
		Payload:     map[string]any{"relpath": capability.Relpath()},
	}
	apply := func() error { return c.materialize(rt, capability) }
	rollback := func() error { return c.remove(rt, capability) }
	evaluate := func() (bool, error) {
		trial, err := c.Trial(rt, capability)
		if err != nil {
			return false, err
		}
		return trial.Passed, nil
	}
	return Evolver{}.Propose(rt, change, apply, rollback, approval, evaluate)
}

// materialize writes the script into the Sandbox and binds a tool whose handler
// runs it there. The handler is the whole safety story: it shells to
// `python3 <script>` inside the box and returns its stdout -- it does not, and
// cannot, run the authored code in this process.
func (c Coder) materialize(rt *Runtime, capability CodeCapability) error {
	sandbox, err := coderSandbox(rt)
	if err != nil {
		return err
	}
	if _, err := sandbox.WriteText(capability.Relpath(), capability.Source); err != nil {
		return err
	}
	relpath := capability.Relpath()
	name := capability.Name
	handler := func(args map[string]any) (string, error) {
		payload, err := json.Marshal(args)
		if err != nil {
			return "", err
		}
		outcome := sandbox.RunArgv([]string{"python3", relpath, string(payload)})
		if outcome.ReturnCode != 0 {
			return fmt.Sprintf("capability %q failed (exit %d): %s", name, outcome.ReturnCode,
				orDefault(strings.TrimSpace(outcome.Stderr), "no output")), nil
		}
		return outcome.Stdout, nil
	}
	// Idempotent: replace any prior binding of this capability.
	rt.ToolBinder.remove(name)
	rt.ToolBinder.add(&BoundTool{Name: name, Description: orDefault(capability.Description, name), Handler: handler})
	return nil
}

// remove rolls a capability back out: off disk and out of the tool binder.
func (Coder) remove(rt *Runtime, capability CodeCapability) error {
	if sandbox, ok := rt.Sandbox.(*Sandbox); ok {
		if _, err := sandbox.Remove(capability.Relpath()); err != nil {
			return err
		}
	}
	rt.ToolBinder.remove(capability.Name)
	return nil
}

// coderSandbox returns the runtime's *Sandbox, or an error naming the
// requirement -- no self-authored code is materialized or run without one.
func coderSandbox(rt *Runtime) (*Sandbox, error) {
	if sandbox, ok := rt.Sandbox.(*Sandbox); ok && sandbox != nil {
		return sandbox, nil
	}
	return nil, fmt.Errorf("self-authored code requires a Sandbox to run in -- confine the runtime with " +
		"AttachSandbox before letting it code for itself (model-authored code never runs in-process)")
}

// recordCoder lands one coder step on the runtime's audit spine.
func recordCoder(rt *Runtime, name, input, output string) {
	if rt == nil || rt.ReasoningLog == nil {
		return
	}
	rt.ReasoningLog.Record(Record{
		Stage:  "coder",
		Inputs: map[string]any{"name": name, "input": input},
		Output: output,
	})
}

func passedLabel(passed bool) string {
	if passed {
		return "PASSED"
	}
	return "FAILED"
}

// firstChars returns up to n bytes of s, on a rune boundary.
func firstChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return truncate(s, n)
}
