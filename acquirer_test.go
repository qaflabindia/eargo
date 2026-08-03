package ear

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func acquirerRuntime(t *testing.T) *Runtime {
	t.Helper()
	rt := NewRuntime("A")
	rt.Strategy = &Strategy{}
	return rt
}

// -- the evolution fence -----------------------------------------------------

func TestAcquirerRefusesCreationWhenToolAdapterNotAllowed(t *testing.T) {
	rt := acquirerRuntime(t)
	rt.EnableEvolution(&EvolutionPolicy{AllowedChanges: []string{"skill_prompt"}}) // tool_adapter not allowed

	refusal := (Acquirer{}).CreateTool(rt, "wire_transfer", "Moves money.", "")
	if !strings.HasPrefix(refusal, "Refused by the evolution policy") {
		t.Errorf("acquisition should be fenced by the evolution policy, got %q", refusal)
	}
	if len(rt.Strategy.Tools) != 0 {
		t.Error("a refused tool must not be declared")
	}
}

func TestAcquirerStillCreatesWhenToolAdapterIsAllowed(t *testing.T) {
	rt := acquirerRuntime(t)
	policy := NewEvolutionPolicy()
	policy.AllowedChanges = []string{"skill_prompt", "tool_adapter"}
	rt.EnableEvolution(policy)

	if result := (Acquirer{}).CreateTool(rt, "rate_lookup", "Looks up a rate.", ""); !strings.Contains(result, "Declared tool 'rate_lookup'") {
		t.Errorf("an allowed tool_adapter change should declare the tool, got %q", result)
	}
}

func TestAcquirerUnchangedWhenEvolutionNeverEnabled(t *testing.T) {
	rt := acquirerRuntime(t)
	if result := (Acquirer{}).CreateTool(rt, "rate_lookup", "Looks up a rate.", ""); !strings.Contains(result, "Declared tool 'rate_lookup'") {
		t.Errorf("with no policy the fence does not apply, got %q", result)
	}
}

// -- reading -----------------------------------------------------------------

func TestAcquirerListsAndViewsDeclaredToolsAndSkills(t *testing.T) {
	rt := acquirerRuntime(t)
	rt.Strategy.Tools = []Tool{{Name: "amortization_calculator", Description: "computes the monthly payment", Origin: "authored"}}
	skill := &Skill{Name: "risk_grade", Prompt: "grade the risk"}
	rt.Processes = []*Process{{Name: "P", Workflows: []*Workflow{{Name: "W", Personas: []*Persona{{Name: "Analyst", Skills: []*Skill{skill}}}}}}}

	listing := (Acquirer{}).ListTools(rt)
	if !strings.Contains(listing, "amortization_calculator (authored, declared)") {
		t.Errorf("listing should name the authored tool: %q", listing)
	}
	if !strings.Contains(listing, "risk_grade (skill, prompt-only)") {
		t.Errorf("listing should name the prompt-only skill: %q", listing)
	}

	view := (Acquirer{}).ViewTool(rt, "amortization_calculator")
	if !strings.Contains(view, "Origin: authored") || !strings.Contains(view, "computes the monthly payment") {
		t.Errorf("view should render the full declaration: %q", view)
	}
	if got := (Acquirer{}).ViewTool(rt, "nope"); got != "No tool or skill named 'nope' is declared." {
		t.Errorf("an unknown name should report absent, got %q", got)
	}
}

// -- growing + persistence ---------------------------------------------------

func TestAcquirerCreateToolDeclaresAndPersists(t *testing.T) {
	rt := acquirerRuntime(t)
	rt.ToolsPath = filepath.Join(t.TempDir(), ".ear", "tools.md")

	result := (Acquirer{}).CreateTool(rt, "fetch_rate_sheet", "Look up today's published rate sheet.", "")
	if !strings.Contains(result, "Declared tool 'fetch_rate_sheet'") {
		t.Fatalf("create result = %q", result)
	}
	if !hasTool(rt, "fetch_rate_sheet") {
		t.Error("the tool should be in the strategy")
	}

	data, err := os.ReadFile(rt.ToolsPath)
	if err != nil {
		t.Fatalf("tools.md should be persisted: %v", err)
	}
	if !strings.Contains(string(data), "## fetch_rate_sheet") || !strings.Contains(string(data), "Status: active") {
		t.Errorf("persisted file should carry the active declaration:\n%s", data)
	}

	// A duplicate name is refused rather than shadowing the first.
	if refusal := (Acquirer{}).CreateTool(rt, "fetch_rate_sheet", "Something else.", ""); !strings.Contains(refusal, "already declared") {
		t.Errorf("a duplicate name should be refused, got %q", refusal)
	}

	// Declared, never auto-bound.
	if _, ok := rt.ToolBinder.Get("fetch_rate_sheet"); ok {
		t.Error("a declared tool must not be bound until a handler binds it")
	}
}

func TestAcquirerRetireToolRefusesAuthoredAndRetiresAcquired(t *testing.T) {
	rt := acquirerRuntime(t)
	rt.ToolsPath = filepath.Join(t.TempDir(), ".ear", "tools.md")
	rt.Strategy.Tools = []Tool{{Name: "amortization_calculator", Description: "authored", Origin: "authored"}}

	if refusal := (Acquirer{}).RetireTool(rt, "amortization_calculator", ""); !strings.Contains(refusal, "authored in memory.md") {
		t.Errorf("an authored tool must not be retired by code, got %q", refusal)
	}
	if !hasTool(rt, "amortization_calculator") {
		t.Error("the authored tool should still be declared")
	}

	(Acquirer{}).CreateTool(rt, "scratch_tool", "A throwaway tool.", "")
	if result := (Acquirer{}).RetireTool(rt, "scratch_tool", "no longer needed"); result != "Retired tool 'scratch_tool'." {
		t.Errorf("retire result = %q", result)
	}
	if hasTool(rt, "scratch_tool") {
		t.Error("a retired tool should be gone from the strategy")
	}

	data, _ := os.ReadFile(rt.ToolsPath)
	if !strings.Contains(string(data), "Status: retired -- no longer needed") {
		t.Errorf("the rotation note should replace the entry:\n%s", data)
	}
	if got := (Acquirer{}).RetireTool(rt, "not_a_tool", ""); got != "No tool named 'not_a_tool' is declared." {
		t.Errorf("retiring an unknown tool should report absent, got %q", got)
	}
}

func TestLoadAcquiredToolsMergesActiveAndMemoryWinsOnClash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.md")
	if err := os.WriteFile(path, []byte(
		"# Acquired Tools\n\n"+
			"## fresh_tool\n\nDescription: a newly grown tool\nStatus: active\n\n"+
			"## gone_tool\n\nDescription: retired one\nStatus: retired -- obsolete\n\n"+
			"## existing\n\nDescription: from tools.md, should lose\nStatus: active\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	strategy := &Strategy{Tools: []Tool{{Name: "existing", Description: "authored in memory.md", Origin: "authored"}}}
	added, err := LoadAcquiredTools(nil, path, strategy)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || added[0].Name != "fresh_tool" {
		t.Fatalf("only the active, non-clashing tool should merge, got %+v", added)
	}
	// The retired one is skipped and the memory.md declaration wins the clash.
	for _, tool := range strategy.Tools {
		if tool.Name == "gone_tool" {
			t.Error("a retired tool must not be merged")
		}
		if tool.Name == "existing" && tool.Description != "authored in memory.md" {
			t.Error("memory.md should win a name clash")
		}
	}
}

// -- model-facing surface + sandbox confinement ------------------------------

func TestAcquirerExposesItselfAsBoundTools(t *testing.T) {
	rt := acquirerRuntime(t)
	rt.ToolsPath = filepath.Join(t.TempDir(), ".ear", "tools.md")
	for _, tool := range (Acquirer{}).AsTools(rt) {
		rt.ToolBinder.add(tool)
	}
	for _, name := range []string{"list_tools", "view_tool", "create_tool", "retire_tool"} {
		if _, ok := rt.ToolBinder.Get(name); !ok {
			t.Errorf("acquirer tool %q should be bound", name)
		}
	}
	ctx := context.Background()
	if out := rt.InvokeTool(ctx, "create_tool", map[string]any{"name": "grown", "description": "made mid-loop"}); !strings.Contains(out, "Declared tool 'grown'") {
		t.Errorf("create_tool through the loop = %q", out)
	}
	if out := rt.InvokeTool(ctx, "list_tools", nil); !strings.Contains(out, "grown") {
		t.Errorf("list_tools should reflect the new tool, got %q", out)
	}
}

func TestAcquirerConfinesACreatedToolInsideTheSandbox(t *testing.T) {
	sb, err := CreateSandbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := acquirerRuntime(t)
	rt.Sandbox = sb // a confining sandbox overrides the host ToolsPath

	(Acquirer{}).CreateTool(rt, "boxed_tool", "grown inside the pod", "")
	if !sb.Exists(".ear/tools.md") {
		t.Fatal("a self-declared tool should persist inside the sandbox")
	}
	text, _ := sb.ReadText(".ear/tools.md")
	if !strings.Contains(text, "## boxed_tool") {
		t.Errorf("the sandboxed tools.md should hold the declaration:\n%s", text)
	}

	// A fresh strategy reloads it from inside the box.
	strategy := &Strategy{}
	added, err := LoadAcquiredTools(sb, ".ear/tools.md", strategy)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 1 || added[0].Name != "boxed_tool" {
		t.Errorf("the sandboxed tool should reload, got %+v", added)
	}
}

func hasTool(rt *Runtime, name string) bool {
	for _, tool := range rt.Strategy.Tools {
		if Normalize(tool.Name) == Normalize(name) {
			return true
		}
	}
	return false
}
