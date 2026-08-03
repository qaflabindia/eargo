package ear

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSandboxConfinesTheFilesystemAndRefusesEscapes(t *testing.T) {
	box, err := CreateSandbox(filepath.Join(t.TempDir(), "box"), WithSandboxName("t"))
	if err != nil {
		t.Fatal(err)
	}

	entries, _ := box.List("")
	if got := strings.Join(entries, ","); got != "outputs/,uploads/,workspace/" {
		t.Errorf("scaffold = %q, want the three standard areas", got)
	}

	if n, err := box.WriteText("workspace/notes.md", "hello"); err != nil || n != 5 {
		t.Fatalf("WriteText = %d, %v", n, err)
	}
	if text, err := box.ReadText("workspace/notes.md"); err != nil || text != "hello" {
		t.Fatalf("ReadText = %q, %v", text, err)
	}

	for _, escape := range []string{"../escape.txt", "/etc/passwd", "workspace/../../x"} {
		if _, err := box.Resolve(escape); err == nil {
			t.Errorf("Resolve(%q) should refuse to escape the sandbox", escape)
		} else {
			var violation *SandboxViolationError
			if !errors.As(err, &violation) {
				t.Errorf("Resolve(%q) should be a *SandboxViolationError, got %T", escape, err)
			}
		}
	}
	if _, err := box.WriteText("../outside.txt", "nope"); err == nil {
		t.Error("WriteText outside the box must be refused")
	}
}

func TestSandboxRunStripsSecretsCapsTimeAndCaptures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses unix command-line utilities")
	}
	box, err := CreateSandbox(filepath.Join(t.TempDir(), "box"), WithSandboxName("t"), WithSandboxTimeout(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}

	// A command runs, its output and exit code captured.
	ran := box.RunArgv([]string{"echo", "hi from the box"})
	if !ran.OK() || !strings.Contains(ran.Stdout, "hi from the box") || ran.ReturnCode != 0 {
		t.Fatalf("echo result = %+v", ran)
	}

	// The ambient environment's secrets never reach the child.
	t.Setenv("EAR_SECRET_TEST", "topsecret")
	leaked := box.RunArgv([]string{"printenv", "EAR_SECRET_TEST"})
	if strings.Contains(leaked.Stdout, "topsecret") {
		t.Errorf("an ambient secret leaked into the sandbox: %q", leaked.Stdout)
	}

	// But an explicitly passed variable is available.
	passed := box.RunArgv([]string{"printenv", "FOO"}, RunEnv(map[string]string{"FOO": "bar"}))
	if strings.TrimSpace(passed.Stdout) != "bar" {
		t.Errorf("an explicitly passed env var should reach the child, got %q", passed.Stdout)
	}

	// A command over the wall-clock limit is killed and marked.
	slow := box.RunArgv([]string{"sleep", "5"}, RunTimeout(1*time.Second))
	if !slow.TimedOut {
		t.Errorf("a command over the limit should be marked timed out: %+v", slow)
	}
}

func TestShellSyntaxTokenFlagsOperatorsNeverQuotedContent(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"ls", "-la", "workspace/", "&&", "cat", "f"}, "&&"},
		{[]string{"python3", "a.py", ";", "echo", "done"}, ";"},
		{[]string{"cmd", "|", "tee", "out.txt"}, "|"},
		{[]string{"python3", "a.py", ">", "out.txt"}, ">"},
		{[]string{"python3", "a.py", "2>&1"}, "2>&1"},
		{[]string{"echo", "$(date)"}, "$(date)"},
		{[]string{"echo", "`date`"}, "`date`"},
		{[]string{"cd", "somewhere"}, "cd"},
		// A token that merely contains a shell character is not a false positive.
		{[]string{"grep", "a;b", "file.txt"}, ""},
		{[]string{"python3", "-c", "print(1 if x>1 else 0)"}, ""},
		{[]string{"ls", "-la"}, ""},
	}
	for _, c := range cases {
		if got := shellSyntaxToken(c.argv); got != c.want {
			t.Errorf("shellSyntaxToken(%v) = %q, want %q", c.argv, got, c.want)
		}
	}
}

func TestSandboxRunRejectsShellSyntaxAndNeverRunsIt(t *testing.T) {
	box, err := CreateSandbox(filepath.Join(t.TempDir(), "box"), WithSandboxName("t"))
	if err != nil {
		t.Fatal(err)
	}
	result := box.Run("ls -la workspace/ 2>&1 | tee out.txt; echo done")
	if result.ReturnCode != 126 || result.OK() {
		t.Fatalf("shell syntax should fail fast with exit 126, got %+v", result)
	}
	if !strings.Contains(result.Stderr, "literal argument") {
		t.Errorf("the error should be actionable, got %q", result.Stderr)
	}
	if box.Exists("out.txt") {
		t.Error("the redirect target must never be created -- nothing was executed")
	}

	redirect := box.Run("echo hi > workspace/should-not-exist.txt")
	if redirect.ReturnCode != 126 || box.Exists("workspace/should-not-exist.txt") {
		t.Error("a redirect must be refused and never run")
	}
}

func TestSandboxRunStillRunsPlainCommandWithShellLookingQuotedArgs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses unix command-line utilities")
	}
	box, err := CreateSandbox(filepath.Join(t.TempDir(), "box"), WithSandboxName("t"))
	if err != nil {
		t.Fatal(err)
	}
	// The argument contains shell characters but, quoted, is legitimate content.
	listed := box.RunArgv([]string{"echo", "a;b>c"})
	if !listed.OK() || !strings.Contains(listed.Stdout, "a;b>c") {
		t.Errorf("a quoted shell-looking argument should run in the list form: %+v", listed)
	}
	stringed := box.Run(`echo "a;b>c"`)
	if !stringed.OK() || strings.TrimSpace(stringed.Stdout) != "a;b>c" {
		t.Errorf("a quoted shell-looking argument should run in the string form: %+v", stringed)
	}
}

func TestSandboxToolsRunThroughInvokeToolAndEscapesReturnAsText(t *testing.T) {
	box, err := CreateSandbox(filepath.Join(t.TempDir(), "box"), WithSandboxName("t"))
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime("Boxed").AttachSandbox(box)

	for _, name := range []string{"read_file", "write_file", "list_files", "run_shell"} {
		if _, ok := rt.ToolBinder.Get(name); !ok {
			t.Errorf("sandbox tool %q was not bound", name)
		}
	}

	wrote := rt.InvokeTool(context.Background(), "write_file", map[string]any{"path": "outputs/o.txt", "content": "data"})
	if !strings.Contains(wrote, "wrote 4 characters") {
		t.Errorf("write_file result = %q", wrote)
	}
	if text, _ := box.ReadText("outputs/o.txt"); text != "data" {
		t.Errorf("the tool should have written through the confined path, read back %q", text)
	}

	// A path escape is a tool failure returned to the model, on the record.
	escaped := rt.InvokeTool(context.Background(), "read_file", map[string]any{"path": "../../secret"})
	if !strings.Contains(escaped, "escapes the sandbox") {
		t.Errorf("a path escape should return as text, got %q", escaped)
	}
	var last Record
	for rec := range rt.ReasoningLog.Records() {
		if rec.Stage == "tool" {
			last = rec
		}
	}
	if last.Inputs["tool"] != "read_file" {
		t.Errorf("the escape attempt should be recorded against read_file, got %+v", last.Inputs)
	}
}

func TestSandboxCapabilitiesCheckLiveNeverAssume(t *testing.T) {
	box, err := CreateSandbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	report := box.Capabilities("definitely_not_a_real_binary_xyz")
	if avail, _ := report["definitely_not_a_real_binary_xyz"]["available"].(bool); avail {
		t.Error("a missing binary must report unavailable")
	}
	if runtime.GOOS != "windows" {
		present := box.Capabilities("sh")
		if path, _ := present["sh"]["path"].(string); path == "" {
			t.Error("a present binary should report its resolved path")
		}
	}
}

func TestSandboxChildNestsAndCloseCleansOnlyTemp(t *testing.T) {
	box, err := CreateSandbox("") // temporary root, owned by this sandbox
	if err != nil {
		t.Fatal(err)
	}
	root := box.Root

	child, err := box.Child("Sub Agent #1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(child.Root, filepath.Join(root, "subagents")) {
		t.Errorf("a child should nest under the parent's subagents dir, got %q", child.Root)
	}
	if _, err := os.Stat(filepath.Join(child.Root, "workspace")); err != nil {
		t.Errorf("a child should be scaffolded: %v", err)
	}

	if err := box.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Error("Close should remove a sandbox's own temporary root")
	}

	// An author-named root is never deleted underneath them.
	named := t.TempDir()
	kept, err := CreateSandbox(named)
	if err != nil {
		t.Fatal(err)
	}
	if err := kept.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(named); err != nil {
		t.Error("Close must not delete an author-named root")
	}
}

func TestAttachSandboxSatisfiesEvolutionSandboxGate(t *testing.T) {
	box, err := CreateSandbox(t.TempDir(), WithSandboxName("evo"))
	if err != nil {
		t.Fatal(err)
	}
	policy := permissivePolicy()
	policy.RequireSandbox = true
	rt := NewRuntime("confined").EnableEvolution(policy)

	// Unconfined, the require-sandbox gate refuses.
	if _, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil); err == nil {
		t.Fatal("an unconfined runtime should fail the require-sandbox gate")
	}

	// A real sandbox attached satisfies the gate.
	rt.AttachSandbox(box)
	note, err := rt.Evolve(skillPromptChange(), noop, nil, nil, nil)
	if err != nil || !strings.Contains(note, "promoted") {
		t.Fatalf("a confined runtime should promote: note=%q err=%v", note, err)
	}
}
