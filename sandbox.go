package ear

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Sandbox -- each runtime instance's own filesystem-confined, time-limited
// workspace, built from the standard library alone.
//
// What a heavyweight harness provides with Docker, EAR provides with os,
// os/exec and path/filepath: a per-instance root directory the runtime's file
// tools are confined to, and a Run that executes commands inside it with a
// wall-clock timeout, its output captured and capped, and an environment
// stripped of the ambient process's secrets -- so a spawned command never
// inherits the deployment's API keys.
//
// The boundary is enforcement, not judgment (the control-plane pattern the
// whole runtime follows): code confines paths and bounds time; the model still
// decides *what* to read, write or run, and every action lands on the trail
// through the same InvokeTool handler as any tool. A path that tries to escape
// the root fails with a *SandboxViolationError, wrapped by the binder back to
// the model as text.
//
// Honesty, the way a serious system states it: a pure-stdlib Sandbox is a
// *containment convention* for EAR's own cooperative file tools plus a *time
// boundary* for the commands it spawns. It is **not** a security jail against
// hostile code -- cwd confinement is not chroot, and a determined subprocess
// can still read outside the root. For a true isolation boundary, plug an
// OS-container provider into Runtime.Sandbox: the field is an `any`, so any
// value carrying the same Resolve/ReadText/WriteText/Run/AsTools surface can
// stand in and the rest of the runtime never changes.
//
// One deliberate difference from the Python original: the CPU/memory rlimits
// Python sets with a fork-time preexec_fn are not carried over -- Go's stdlib
// os/exec has no per-child rlimit hook, and this package keeps its zero
// third-party dependency (x/sys would be required). The wall-clock Timeout,
// enforced by killing the whole process group, is the resource bound; a memory
// cap is a job for the OS-container seam above.

// SandboxViolationError reports a path or action that tried to leave the
// sandbox. Like a governance stop it is a refusal, not a fault, and the tool
// binder returns it to the model as text.
type SandboxViolationError struct{ Detail string }

func (e *SandboxViolationError) Error() string { return "sandbox violation: " + e.Detail }

// DefaultSandboxTimeout bounds a single command when the sandbox sets none.
const DefaultSandboxTimeout = 30 * time.Second

// DefaultMaxOutputBytes caps how much of a command's stdout/stderr is retained.
const DefaultMaxOutputBytes = 64 * 1024

// sandboxScaffold is the workspace layout every sandbox lays down: where it
// works, what it was given, what it produced.
var sandboxScaffold = []string{"workspace", "outputs", "uploads"}

// defaultEnvAllowlist is the only ambient environment a spawned command may
// see. Everything else -- credentials, tokens, ambient config -- is withheld
// unless the caller passes it explicitly.
var defaultEnvAllowlist = []string{"PATH", "HOME", "LANG", "LC_ALL", "TZ", "TMPDIR"}

// shellOperatorTokens are whole tokens that mean a caller wrote shell syntax
// Run will never interpret -- checked against whole argv tokens, never free
// substrings, so a semicolon *inside* one quoted token is never a false alarm.
var shellOperatorTokens = map[string]bool{
	"&&": true, "||": true, ";": true, "|": true, ">": true, ">>": true, "<": true, "<<": true,
}

// SandboxResult is the outcome of one sandboxed command: what it printed, how
// it ended, and whether the time or output limits cut it off.
type SandboxResult struct {
	ReturnCode int
	Stdout     string
	Stderr     string
	DurationMs int64
	TimedOut   bool
	Truncated  bool
}

// OK reports a clean exit that was not cut off by the wall-clock limit.
func (r SandboxResult) OK() bool { return r.ReturnCode == 0 && !r.TimedOut }

// Render is the result as the text a tool hands back to the model.
func (r SandboxResult) Render() string {
	var parts []string
	if strings.TrimSpace(r.Stdout) != "" {
		parts = append(parts, strings.TrimRight(r.Stdout, " \t\r\n"))
	}
	if strings.TrimSpace(r.Stderr) != "" {
		parts = append(parts, "[stderr]\n"+strings.TrimRight(r.Stderr, " \t\r\n"))
	}
	status := fmt.Sprintf("exit %d", r.ReturnCode)
	if r.TimedOut {
		status = "timed out"
	}
	note := fmt.Sprintf("[%s, %d ms", status, r.DurationMs)
	if r.Truncated {
		note += ", output truncated"
	}
	return strings.Join(append(parts, note+"]"), "\n")
}

// Sandbox is one runtime instance's isolated workspace: a confined filesystem
// and a governed command runner. Build one with CreateSandbox.
type Sandbox struct {
	Root           string
	Name           string
	Timeout        time.Duration
	MaxOutputBytes int
	EnvAllowlist   []string
	Ephemeral      bool

	temp bool // this sandbox created its own temp root and owns its removal
}

// SandboxOption configures a sandbox at creation.
type SandboxOption func(*Sandbox)

// WithSandboxName labels the sandbox (used in violation messages and children).
func WithSandboxName(name string) SandboxOption {
	return func(s *Sandbox) { s.Name = name }
}

// WithSandboxTimeout sets the default wall-clock bound on a command.
func WithSandboxTimeout(d time.Duration) SandboxOption {
	return func(s *Sandbox) { s.Timeout = d }
}

// WithMaxOutputBytes caps how much command output is retained.
func WithMaxOutputBytes(n int) SandboxOption {
	return func(s *Sandbox) { s.MaxOutputBytes = n }
}

// WithEnvAllowlist replaces the ambient environment a command may see.
func WithEnvAllowlist(keys ...string) SandboxOption {
	return func(s *Sandbox) { s.EnvAllowlist = keys }
}

// AsEphemeral marks the sandbox for cleanup by Close even when it was rooted at
// a caller-named directory.
func AsEphemeral() SandboxOption {
	return func(s *Sandbox) { s.Ephemeral = true }
}

// CreateSandbox opens a sandbox. With an empty root a fresh temporary directory
// is used (and removed by Close); with a root, that directory is the box and is
// never deleted underneath the author unless AsEphemeral is set.
func CreateSandbox(root string, opts ...SandboxOption) (*Sandbox, error) {
	temp := root == ""
	if temp {
		dir, err := os.MkdirTemp("", "ear-sandbox-")
		if err != nil {
			return nil, err
		}
		root = dir
	}
	s := &Sandbox{
		Root:           root,
		Name:           "sandbox",
		Timeout:        DefaultSandboxTimeout,
		MaxOutputBytes: DefaultMaxOutputBytes,
		EnvAllowlist:   defaultEnvAllowlist,
		temp:           temp,
	}
	for _, opt := range opts {
		opt(s)
	}
	if err := s.scaffold(); err != nil {
		return nil, err
	}
	return s, nil
}

// scaffold lays down the root and its workspace/outputs/uploads areas.
func (s *Sandbox) scaffold() error {
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return err
	}
	for _, area := range sandboxScaffold {
		if err := os.MkdirAll(filepath.Join(s.Root, area), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Child opens a nested sandbox for a spawned subagent, rooted beneath this one
// -- so isolation nests instance-within-instance.
func (s *Sandbox) Child(name string) (*Sandbox, error) {
	safe := sandboxSlug(name)
	child := &Sandbox{
		Root:           filepath.Join(s.Root, "subagents", safe),
		Name:           s.Name + "/" + safe,
		Timeout:        s.Timeout,
		MaxOutputBytes: s.MaxOutputBytes,
		EnvAllowlist:   s.EnvAllowlist,
	}
	if err := child.scaffold(); err != nil {
		return nil, err
	}
	return child, nil
}

// Close removes the workspace if this sandbox created a temporary one, or was
// marked ephemeral. A sandbox rooted at an author-named directory is otherwise
// never deleted.
func (s *Sandbox) Close() error {
	if (s.temp || s.Ephemeral) && s.Root != "" {
		return os.RemoveAll(s.Root)
	}
	return nil
}

// -- confined filesystem ------------------------------------------------------

// Resolve returns an absolute path inside the sandbox, or a
// *SandboxViolationError. Absolute paths and any ".." that escapes the root are
// refused -- the whole point of the box. Symlinks are resolved where they
// exist, so a link inside the box cannot be used to step outside it.
func (s *Sandbox) Resolve(relpath string) (string, error) {
	if filepath.IsAbs(relpath) {
		return "", &SandboxViolationError{Detail: fmt.Sprintf("absolute path %q is outside the sandbox %q", relpath, s.Name)}
	}
	root, err := filepath.Abs(s.Root)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	target := filepath.Join(root, relpath)
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", &SandboxViolationError{Detail: fmt.Sprintf("path %q escapes the sandbox %q", relpath, s.Name)}
	}
	return target, nil
}

// ReadText reads a confined file as UTF-8 text.
func (s *Sandbox) ReadText(relpath string) (string, error) {
	target, err := s.Resolve(relpath)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// WriteText writes text to a confined file, creating parent directories as
// needed, and returns how many bytes were written.
func (s *Sandbox) WriteText(relpath, text string) (int, error) {
	target, err := s.Resolve(relpath)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
		return 0, err
	}
	return len(text), nil
}

// Exists reports whether a confined path exists. A path that escapes the box is
// reported as not existing rather than as an error.
func (s *Sandbox) Exists(relpath string) bool {
	target, err := s.Resolve(relpath)
	if err != nil {
		return false
	}
	_, err = os.Stat(target)
	return err == nil
}

// Remove deletes a confined file or directory. Removing the root itself is
// refused; removing something already gone is not an error.
func (s *Sandbox) Remove(relpath string) (bool, error) {
	target, err := s.Resolve(relpath)
	if err != nil {
		return false, err
	}
	root, _ := filepath.Abs(s.Root)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if target == root {
		return false, &SandboxViolationError{Detail: "refusing to remove the sandbox root itself"}
	}
	info, err := os.Stat(target)
	if err != nil {
		return false, nil
	}
	if info.IsDir() {
		return true, os.RemoveAll(target)
	}
	return true, os.Remove(target)
}

// List returns the entries in a confined subdirectory, sorted, with a trailing
// "/" on directories. A non-directory (or missing) path lists empty.
func (s *Sandbox) List(subdir string) ([]string, error) {
	target, err := s.Resolve(subdir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// -- governed execution -------------------------------------------------------

// runConfig carries the per-call overrides for a command.
type runConfig struct {
	timeout time.Duration
	stdin   string
	env     map[string]string
}

// RunOption overrides a single command's timeout, stdin or environment.
type RunOption func(*runConfig)

// RunTimeout overrides the wall-clock bound for one command.
func RunTimeout(d time.Duration) RunOption { return func(c *runConfig) { c.timeout = d } }

// RunStdin feeds text to a command's standard input.
func RunStdin(text string) RunOption { return func(c *runConfig) { c.stdin = text } }

// RunEnv adds variables to a command's environment, over the allowlist.
func RunEnv(env map[string]string) RunOption { return func(c *runConfig) { c.env = env } }

// Run executes a command string inside the sandbox. It is not a shell: &&, ||,
// ;, |, >, <, backticks and $(...) are never interpreted -- they are caught up
// front and refused with an actionable error rather than passed as literal
// arguments and silently misread (the "exit 0, no output" trap). To chain
// steps, make separate calls: write a script with WriteText and run it, or run
// a command then ReadText what it wrote.
func (s *Sandbox) Run(command string, opts ...RunOption) SandboxResult {
	argv := commandWords(command)
	if len(argv) == 0 {
		return SandboxResult{ReturnCode: 126, Stderr: "empty command"}
	}
	if token := shellSyntaxToken(argv); token != "" {
		return SandboxResult{
			ReturnCode: 126,
			Stderr: fmt.Sprintf("%q was passed as a literal argument, not executed as an operator -- "+
				"this runs one program via a subprocess, never a shell: no && || ; | > < backticks or "+
				"$(...). Run one plain command per call; chain steps by writing a script (write_file) and "+
				"running it, or by reading a file in a separate call.", token),
		}
	}
	return s.execute(argv, opts...)
}

// RunArgv executes a command given as an explicit argument vector. Because the
// arguments are already separated, no shell-syntax guard applies -- an argument
// that merely contains a shell character is run as-is.
func (s *Sandbox) RunArgv(argv []string, opts ...RunOption) SandboxResult {
	if len(argv) == 0 {
		return SandboxResult{ReturnCode: 126, Stderr: "empty command"}
	}
	return s.execute(argv, opts...)
}

// execute runs one argv inside the box: cwd is the root, the clock is capped,
// the environment carries no ambient secrets, and a timeout kills the whole
// process group. It never returns an error -- a failure is in the result, so it
// can be handed back to the model as text.
func (s *Sandbox) execute(argv []string, opts ...RunOption) SandboxResult {
	cfg := runConfig{timeout: s.Timeout}
	if cfg.timeout <= 0 {
		cfg.timeout = DefaultSandboxTimeout
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = s.Root
	cmd.Env = s.childEnv(cfg.env)
	cmd.Stdin = strings.NewReader(cfg.stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// Own process group, so a timeout kills the command's children too, and the
	// cancel kills the group rather than only the immediate process.
	applyProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = 5 * time.Second

	started := time.Now()
	err := cmd.Run()
	durationMs := time.Since(started).Milliseconds()
	timedOut := ctx.Err() == context.DeadlineExceeded

	// ProcessState is nil only when the program never launched.
	if err != nil && cmd.ProcessState == nil {
		return SandboxResult{
			ReturnCode: 127,
			Stderr:     fmt.Sprintf("could not launch %q in sandbox %q: %v", argv[0], s.Name, err),
			DurationMs: durationMs,
		}
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	out, cutOut := s.truncateOutput(stdout.String())
	errText, cutErr := s.truncateOutput(stderr.String())
	return SandboxResult{
		ReturnCode: code,
		Stdout:     out,
		Stderr:     errText,
		DurationMs: durationMs,
		TimedOut:   timedOut,
		Truncated:  cutOut || cutErr,
	}
}

// childEnv builds the command's environment: the allowlisted ambient variables,
// a PATH fallback, and any caller-passed extras on top.
func (s *Sandbox) childEnv(extra map[string]string) []string {
	env := map[string]string{}
	for _, key := range s.EnvAllowlist {
		if value, ok := os.LookupEnv(key); ok {
			env[key] = value
		}
	}
	if _, ok := env["PATH"]; !ok {
		env["PATH"] = orDefault(os.Getenv("PATH"), "/usr/bin:/bin")
	}
	for key, value := range extra {
		env[key] = value
	}
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// truncateOutput caps captured output at MaxOutputBytes, reporting whether it
// cut anything.
func (s *Sandbox) truncateOutput(text string) (string, bool) {
	limit := s.MaxOutputBytes
	if limit <= 0 {
		limit = DefaultMaxOutputBytes
	}
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n…[truncated]", true
}

// Capabilities reports which of the named runtimes are actually reachable on
// this sandbox's PATH and their reported version -- verified by looking the
// binary up and running "--version" through the same confined executor every
// command goes through, never assumed from what an image was supposed to have.
func (s *Sandbox) Capabilities(names ...string) map[string]map[string]any {
	if len(names) == 0 {
		names = []string{"python3", "node", "npm", "pip"}
	}
	report := map[string]map[string]any{}
	for _, name := range names {
		path, err := exec.LookPath(name)
		if err != nil {
			report[name] = map[string]any{"available": false}
			continue
		}
		result := s.execute([]string{name, "--version"}, RunTimeout(5*time.Second))
		version := strings.TrimSpace(result.Stdout)
		if version == "" {
			version = strings.TrimSpace(result.Stderr)
		}
		report[name] = map[string]any{"available": result.OK(), "path": path, "version": version}
	}
	return report
}

// -- as tools -----------------------------------------------------------------

// AsTools exposes the sandbox as EAR tools -- confined file read/write/list and
// a governed single-command runner -- so a runtime's tool loop can act inside
// its box, every call on the trail through InvokeTool. A path escape surfaces as
// a tool failure returned to the model, as does shell syntax Run cannot
// interpret.
func (s *Sandbox) AsTools() []*BoundTool {
	readFile := func(args map[string]any) (string, error) {
		path, _ := args["path"].(string)
		target, err := s.Resolve(path)
		if err != nil {
			return "", err
		}
		data, err := os.ReadFile(target)
		if err != nil {
			return "", err
		}
		if !utf8.Valid(data) {
			// A real failure shape: the model read a binary file and got a bare
			// codec error. Name the situation and the way forward instead.
			return fmt.Sprintf("%s is a binary file (%d bytes), not readable as text. Inspect it by "+
				"writing a small script (write_file) that opens it with the right library and prints what "+
				"you need, then run_shell it.", path, len(data)), nil
		}
		return string(data), nil
	}
	writeFile := func(args map[string]any) (string, error) {
		path, _ := args["path"].(string)
		content, _ := args["content"].(string)
		written, err := s.WriteText(path, content)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %d characters to %s", written, path), nil
	}
	listFiles := func(args map[string]any) (string, error) {
		subdir, _ := args["subdir"].(string)
		entries, err := s.List(subdir)
		if err != nil {
			return "", err
		}
		if len(entries) == 0 {
			return "(empty)", nil
		}
		return strings.Join(entries, "\n"), nil
	}
	runShell := func(args map[string]any) (string, error) {
		command, _ := args["command"].(string)
		return s.Run(command).Render(), nil
	}
	return []*BoundTool{
		{Name: "read_file", Description: "Read a text file from the sandbox workspace.", Parameters: []string{"path"}, Handler: readFile},
		{Name: "write_file", Description: "Write text to a file in the sandbox workspace (creates directories as needed).", Parameters: []string{"path", "content"}, Handler: writeFile},
		{Name: "list_files", Description: "List the files in the sandbox workspace, or a subdirectory of it.", Parameters: []string{"subdir"}, Handler: listFiles},
		{Name: "run_shell", Description: "Run ONE program with plain arguments inside the sandbox -- confined to the workspace and time-limited. Not a shell: && || ; | > < backticks and $(...) are rejected up front.", Parameters: []string{"command"}, Handler: runShell},
	}
}

// AttachSandbox confines the runtime to sb and binds its file/run tools into the
// runtime's tool loop, so self-modification trials and tool calls act inside the
// box. It is the join Evolution's require-sandbox gate looks for.
func (r *Runtime) AttachSandbox(sb *Sandbox) *Runtime {
	r.Sandbox = sb
	for _, tool := range sb.AsTools() {
		r.ToolBinder.add(tool)
	}
	return r
}

// -- helpers ------------------------------------------------------------------

// shellSyntaxToken returns the first argv token that looks like shell syntax
// Run will never interpret, or "". Every check is against a whole token, never
// a free substring, so a quoted argument that merely contains a shell character
// is never a false positive.
func shellSyntaxToken(argv []string) string {
	if len(argv) > 0 && argv[0] == "cd" {
		return "cd"
	}
	for _, token := range argv {
		if shellOperatorTokens[token] {
			return token
		}
		if len(token) > 1 && strings.HasSuffix(token, ";") {
			return token
		}
		if len(token) <= 4 && (strings.HasPrefix(token, ">") || strings.HasPrefix(token, "<") ||
			strings.HasPrefix(token, "1>") || strings.HasPrefix(token, "2>")) {
			return token
		}
		if strings.HasPrefix(token, "$(") || strings.Contains(token, "`") || strings.Contains(token, "$?") {
			return token
		}
	}
	return ""
}

// sandboxSlug folds a subagent name into a safe directory component.
func sandboxSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "subagent"
	}
	return b.String()
}
