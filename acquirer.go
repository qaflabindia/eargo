package ear

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Acquirer -- lets a runtime list, inspect, and grow its own toolset.
//
// EAR's tools are declared in plain English (Tools in memory.md) and bound the
// same way any capability is: a name the stack knows about, wired to a handler
// by the ToolBinder. The Acquirer adds one more layer, native and
// dependency-free -- the runtime's own tools for *managing* that toolset:
//
//	ListTools   every tool and skill the runtime currently knows, one line each
//	            -- name, origin, bound or declared-only
//	ViewTool    one entry's full declaration
//	CreateTool  declare a brand-new tool -- persisted to `.ear/tools.md`
//	            (Section codec, reviewable and diffable) so the runtime's toolset
//	            grows across restarts
//	RetireTool  remove a self-declared tool -- a rotation note replaces the entry
//	            rather than a silent deletion
//
// These four are themselves exposed as BoundTools (AsTools), so the model can
// call them mid-deliberation: a tool that creates tools is how the runtime
// evolves its own capability surface without a line of Go changing -- the
// declaration lands in prose, on disk, exactly as if a human author had typed
// it into memory.md by hand.
//
// Declaring is not binding: a newly-declared tool still needs a handler before
// it executes; until then it is context the model knows about, same as any
// hand-authored, unbound Tool. Only tools this module declared
// (Origin == "acquired") can be retired through it -- a human-authored
// declaration in memory.md is edited by editing memory.md, never rewritten by
// code.
//
// Blast radius: when a Sandbox confines the runtime, CreateTool/RetireTool write
// `.ear/tools.md` *inside that sandbox's root*, through its own confined
// WriteText/ReadText, never straight to the host -- the same containment the
// sandbox's file tools already keep to. Without a Sandbox, persistence stays at
// the stack-level `.ear/tools.md` the runtime's ToolsPath names.
type Acquirer struct{}

var acquirerFieldKeys = []string{"description", "command", "status"}

// -- reading -----------------------------------------------------------------

// ListTools renders one line per capability the runtime currently knows:
// declared tools (authored and acquired), any bound handler tools (MCP, sandbox,
// acquired), and skills -- name, origin, and whether it is bound this session.
func (Acquirer) ListTools(rt *Runtime) string {
	boundKeys := map[string]bool{}
	var bound []*BoundTool
	if rt.ToolBinder != nil {
		bound = rt.ToolBinder.Tools()
		for _, b := range bound {
			boundKeys[Normalize(b.Name)] = true
		}
	}
	declaredKeys := map[string]bool{}

	var lines []string
	for _, tool := range strategyTools(rt) {
		declaredKeys[Normalize(tool.Name)] = true
		status := "declared"
		if boundKeys[Normalize(tool.Name)] {
			status = "bound"
		}
		lines = append(lines, fmt.Sprintf("- %s (%s, %s): %s", tool.Name, toolOrigin(tool), status, orDefault(tool.Description, "no description")))
	}
	// Bound handlers that were never declared as strategy tools -- MCP tools,
	// sandbox tools, and self-authored capabilities.
	for _, b := range bound {
		if !declaredKeys[Normalize(b.Name)] {
			lines = append(lines, fmt.Sprintf("- %s (bound, bound): %s", b.Name, orDefault(b.Description, "no description")))
		}
	}
	for _, skill := range runtimeSkills(rt) {
		handler := "prompt-only"
		if skill.Handler != nil {
			handler = "bound"
		}
		desc := orDefault(skill.Description, orDefault(skill.Prompt, "no description"))
		lines = append(lines, fmt.Sprintf("- %s (skill, %s): %s", skill.Name, handler, desc))
	}
	if len(lines) == 0 {
		return "(no tools or skills declared)"
	}
	return strings.Join(lines, "\n")
}

// ViewTool renders the full declaration of one tool or skill, by name.
func (Acquirer) ViewTool(rt *Runtime, name string) string {
	key := Normalize(name)
	for _, tool := range strategyTools(rt) {
		if Normalize(tool.Name) == key {
			parts := []string{
				"Name: " + tool.Name,
				"Origin: " + toolOrigin(tool),
				"Description: " + orDefault(tool.Description, "(none)"),
			}
			if tool.Command != "" {
				parts = append(parts, "Command: "+tool.Command)
			}
			return strings.Join(parts, "\n")
		}
	}
	if rt.ToolBinder != nil {
		for _, bound := range rt.ToolBinder.Tools() {
			if Normalize(bound.Name) == key {
				parts := []string{"Name: " + bound.Name, "Origin: bound", "Description: " + bound.Description}
				if len(bound.Parameters) > 0 {
					parts = append(parts, "Parameters: "+strings.Join(bound.Parameters, ", "))
				}
				return strings.Join(parts, "\n")
			}
		}
	}
	for _, skill := range runtimeSkills(rt) {
		if Normalize(skill.Name) == key {
			parts := []string{"Name: " + skill.Name, "Origin: skill", "Instruction: " + skill.Instruction()}
			if skill.Version != "" {
				parts = append(parts, "Version: "+skill.Version)
			}
			if skill.Author != "" {
				parts = append(parts, "Author: "+skill.Author)
			}
			return strings.Join(parts, "\n")
		}
	}
	return fmt.Sprintf("No tool or skill named '%s' is declared.", name)
}

// -- growing -----------------------------------------------------------------

// CreateTool declares a brand-new tool: added to the running strategy's Tools
// and appended to `.ear/tools.md` when the runtime can persist, so it survives
// past this session -- reviewable, diffable prose, never a database row. Refuses
// a name already declared (case- and punctuation-folded). Declaring only ever
// appends to the strategy's tools; nothing promotes the name into the executable
// set until something explicitly binds a handler.
func (a Acquirer) CreateTool(rt *Runtime, name, description, command string) string {
	ensureStrategy(rt)
	if refused := a.evolutionRefusal(rt, "create_tool", map[string]any{"name": name}); refused != "" {
		return refused
	}
	key := Normalize(name)
	for _, existing := range rt.Strategy.Tools {
		if Normalize(existing.Name) == key {
			return fmt.Sprintf("A tool named '%s' is already declared -- choose a different name or view it instead.", name)
		}
	}
	tool := Tool{Name: name, Description: description, Command: command, Origin: "acquired"}
	rt.Strategy.Tools = append(rt.Strategy.Tools, tool)

	persisted := ""
	if sandbox, relpath := acquirerStore(rt); relpath != "" {
		if err := appendAcquiredTool(sandbox, relpath, tool); err == nil {
			where := relpath
			if sandbox != nil {
				where = fmt.Sprintf("inside the sandbox at %s", relpath)
			}
			persisted = ", persisted " + where
		}
	}
	a.record(rt, "create_tool", map[string]any{"name": name, "description": description, "command": command},
		fmt.Sprintf("declared '%s'%s", name, persisted))
	return fmt.Sprintf("Declared tool '%s'%s. It is context to the model until a handler binds it "+
		"(an MCP server, a sandbox command, or a Go binding).", name, persisted)
}

// RetireTool removes a self-declared tool. Only tools this module created
// (Origin == "acquired") can be retired this way -- a human-authored tool in
// memory.md is edited by editing memory.md. A rotation note replaces the entry
// in `.ear/tools.md` rather than silently deleting it.
func (a Acquirer) RetireTool(rt *Runtime, name, reason string) string {
	ensureStrategy(rt)
	if refused := a.evolutionRefusal(rt, "retire_tool", map[string]any{"name": name}); refused != "" {
		return refused
	}
	key := Normalize(name)
	index := -1
	for i, tool := range rt.Strategy.Tools {
		if Normalize(tool.Name) == key {
			index = i
			break
		}
	}
	if index < 0 {
		return fmt.Sprintf("No tool named '%s' is declared.", name)
	}
	match := rt.Strategy.Tools[index]
	if toolOrigin(match) != "acquired" {
		return fmt.Sprintf("'%s' is authored in memory.md -- edit memory.md to remove it; retire_tool only manages acquired tools.", match.Name)
	}
	rt.Strategy.Tools = append(rt.Strategy.Tools[:index], rt.Strategy.Tools[index+1:]...)
	if sandbox, relpath := acquirerStore(rt); relpath != "" {
		_ = markToolRetired(sandbox, relpath, match.Name, reason)
	}
	a.record(rt, "retire_tool", map[string]any{"name": match.Name, "reason": reason}, fmt.Sprintf("retired '%s'", match.Name))
	return fmt.Sprintf("Retired tool '%s'.", match.Name)
}

// -- model-facing surface ----------------------------------------------------

// AsTools exposes the Acquirer's own operations as BoundTools, so a live
// deliberation can list, inspect, declare and retire tools the same way it calls
// any other tool -- on the trail, through InvokeTool.
func (a Acquirer) AsTools(rt *Runtime) []*BoundTool {
	return []*BoundTool{
		{
			Name:        "list_tools",
			Description: "List every tool and skill this runtime currently knows, declared or bound.",
			Handler:     func(map[string]any) (string, error) { return a.ListTools(rt), nil },
		},
		{
			Name:        "view_tool",
			Description: "Show the full declaration of one named tool or skill.",
			Parameters:  []string{"name"},
			Handler: func(args map[string]any) (string, error) {
				name, _ := args["name"].(string)
				return a.ViewTool(rt, name), nil
			},
		},
		{
			Name: "create_tool",
			Description: "Declare a brand-new tool by name and description (and optional command) -- " +
				"persisted so the runtime's toolset grows across restarts.",
			Parameters: []string{"name", "description", "command"},
			Handler: func(args map[string]any) (string, error) {
				name, _ := args["name"].(string)
				description, _ := args["description"].(string)
				command, _ := args["command"].(string)
				return a.CreateTool(rt, name, description, command), nil
			},
		},
		{
			Name:        "retire_tool",
			Description: "Remove a previously self-declared tool by name, with a reason.",
			Parameters:  []string{"name", "reason"},
			Handler: func(args map[string]any) (string, error) {
				name, _ := args["name"].(string)
				reason, _ := args["reason"].(string)
				return a.RetireTool(rt, name, reason), nil
			},
		},
	}
}

// -- persistence: `.ear/tools.md` --------------------------------------------

// LoadAcquiredTools reads `.ear/tools.md` (through the sandbox when one is
// given, else the host path) and merges its active, non-retired entries into the
// strategy's declared tools -- skipping any name memory.md already declared, so
// the human-authored file always wins. Returns the tools it added.
func LoadAcquiredTools(sandbox *Sandbox, relpath string, strategy *Strategy) ([]Tool, error) {
	if strategy == nil || relpath == "" {
		return nil, nil
	}
	text, err := readAcquired(sandbox, relpath)
	if err != nil {
		return nil, err
	}
	existing := map[string]bool{}
	for _, tool := range strategy.Tools {
		existing[Normalize(tool.Name)] = true
	}
	var added []Tool
	for _, section := range ParseDocument(text).Sections {
		body := section.StructuredBody(acquirerFieldKeys...)
		if strings.Contains(strings.ToLower(body.Field("status")), "retired") {
			continue
		}
		key := Normalize(section.Name)
		if existing[key] {
			continue
		}
		tool := Tool{Name: section.Name, Description: body.Field("description"), Command: body.Field("command"), Origin: "acquired"}
		strategy.Tools = append(strategy.Tools, tool)
		added = append(added, tool)
		existing[key] = true
	}
	return added, nil
}

// appendAcquiredTool adds one acquired tool's declaration to the end of
// `.ear/tools.md` -- never rewriting what is already there.
func appendAcquiredTool(sandbox *Sandbox, relpath string, tool Tool) error {
	text := "# Acquired Tools\n"
	if acquiredExists(sandbox, relpath) {
		existing, err := readAcquired(sandbox, relpath)
		if err != nil {
			return err
		}
		text = existing
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	block := []string{"\n## " + tool.Name, "", "Description: " + orDefault(tool.Description, "(none)")}
	if tool.Command != "" {
		block = append(block, "Command: "+tool.Command)
	}
	block = append(block, "Status: active", "")
	return writeAcquired(sandbox, relpath, text+strings.Join(block, "\n"))
}

// markToolRetired flips one tool's Status line to retired, in place -- every
// other line is carried forward, so the file stays a full, honest history.
func markToolRetired(sandbox *Sandbox, relpath, name, reason string) error {
	if !acquiredExists(sandbox, relpath) {
		return nil
	}
	text, err := readAcquired(sandbox, relpath)
	if err != nil {
		return err
	}
	key := Normalize(name)
	out := []string{"# Acquired Tools", ""}
	for _, section := range ParseDocument(text).Sections {
		out = append(out, "## "+section.Name)
		for _, line := range section.Lines {
			if Normalize(section.Name) == key && strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "status:") {
				continue
			}
			out = append(out, line)
		}
		if Normalize(section.Name) == key {
			note := "Status: retired"
			if reason != "" {
				note += " -- " + reason
			}
			out = append(out, note)
		}
		out = append(out, "")
	}
	return writeAcquired(sandbox, relpath, strings.TrimRight(strings.Join(out, "\n"), "\n")+"\n")
}

// -- helpers -----------------------------------------------------------------

// evolutionRefusal applies the EvolutionPolicy's verdict on the tool_adapter
// kind, so growing or shrinking the toolset never outruns the fence. With no
// policy enabled, acquisition behaves exactly as before.
func (a Acquirer) evolutionRefusal(rt *Runtime, action string, inputs map[string]any) string {
	if rt.EvolutionPolicy == nil {
		return ""
	}
	refusal := rt.EvolutionPolicy.Refusal("tool_adapter")
	if refusal == "" {
		return ""
	}
	a.record(rt, action, inputs, "refused by the evolution policy -- "+refusal)
	return "Refused by the evolution policy: " + refusal
}

// acquirerStore returns where this runtime's acquired tools persist: inside its
// Sandbox when one confines it (so the footprint stays in the pod's workspace),
// otherwise the stack-level ToolsPath. A nil sandbox with an empty path means
// in-memory only.
func acquirerStore(rt *Runtime) (*Sandbox, string) {
	if sandbox, ok := rt.Sandbox.(*Sandbox); ok && sandbox != nil {
		return sandbox, ".ear/tools.md"
	}
	return nil, rt.ToolsPath
}

func readAcquired(sandbox *Sandbox, relpath string) (string, error) {
	if sandbox != nil {
		return sandbox.ReadText(relpath)
	}
	data, err := os.ReadFile(relpath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func writeAcquired(sandbox *Sandbox, relpath, text string) error {
	if sandbox != nil {
		_, err := sandbox.WriteText(relpath, text)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(relpath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(relpath, []byte(text), 0o644)
}

func acquiredExists(sandbox *Sandbox, relpath string) bool {
	if sandbox != nil {
		return sandbox.Exists(relpath)
	}
	_, err := os.Stat(relpath)
	return err == nil
}

func strategyTools(rt *Runtime) []Tool {
	if rt.Strategy != nil {
		return rt.Strategy.Tools
	}
	return rt.Tools
}

func toolOrigin(tool Tool) string { return orDefault(tool.Origin, "authored") }

// runtimeSkills collects the distinct skills the runtime reasons through, across
// every process, workflow and delegated persona.
func runtimeSkills(rt *Runtime) []*Skill {
	seen := map[string]bool{}
	var out []*Skill
	for _, process := range rt.Processes {
		for _, workflow := range process.Workflows {
			for _, persona := range workflow.DelegatedPersonas() {
				for _, skill := range persona.Skills {
					if skill == nil || seen[Normalize(skill.Name)] {
						continue
					}
					seen[Normalize(skill.Name)] = true
					out = append(out, skill)
				}
			}
		}
	}
	return out
}

func ensureStrategy(rt *Runtime) {
	if rt.Strategy == nil {
		rt.Strategy = &Strategy{}
	}
}

func (Acquirer) record(rt *Runtime, action string, inputs map[string]any, output string) {
	if rt == nil || rt.ReasoningLog == nil {
		return
	}
	merged := map[string]any{"action": action}
	for k, v := range inputs {
		merged[k] = v
	}
	rt.ReasoningLog.Record(Record{Stage: "acquisition", Inputs: merged, Output: output})
}
