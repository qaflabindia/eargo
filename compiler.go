package ear

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// StackCompiler -- compile one acc-skills command centre into a complete EAR
// markdown stack that LoadRuntime reads unchanged.
//
// enterprise.go bound a centre's *constitution* onto a runtime as policies.
// This compiles the *whole centre* into a stack: an operational command centre
// becomes a directory of the same six natural-language files an author would
// otherwise write by hand, so a centre runs as a first-class EAR runtime --
// personas, skills, workflows, knowledge, governance and tenant, all authored
// in English, no code.
//
// The mapping:
//
//	acc-skills artifact                  EAR stack file
//	------------------------------------ -----------------------------------
//	SKILL.md mission prose               persona.md   (the persona's instructions)
//	SKILL.md ## Capabilities             skills.md    (one skill per capability)
//	SKILL.md ## Procedures               workflow.md  (steps delegating to the persona)
//	(a process wrapping the workflows)   process.md   (the runtime's title)
//	references/constitutional_rules.md   policy.md    (via Constitution.ToPolicyMarkdown)
//	references/*.md (the rest)           knowledge/   (documents the Librarian cites)
//	SKILL.md frontmatter org context     tenant.md    (org id, fiscal year)
//	operating strategy                   memory.md    (knowledge sources, audit trail)
//
// Two invariants hold here. **Nothing an author wrote is silently dropped**: a
// `##` section the compiler does not recognize as capabilities or procedures
// folds into the persona's instructions rather than vanishing, and Compile can
// verify the result by loading it (every cross-reference resolves or the
// loader fails loudly). **English stays the source of truth**: the output is
// markdown an author can read, diff and edit -- the compiler is a starting
// point, not a lock-in.

var (
	compilerHeadingRe = regexp.MustCompile(`^(#{1,6})\s+(.*\S)\s*$`)
)

// labelNoise are words dropped when abbreviating a centre's name into a short
// label used for the persona and process ("Agentic Finance Command Centre" ->
// "Finance").
var labelNoise = map[string]bool{"agentic": true, "command": true, "centre": true, "center": true, "the": true, "of": true, "and": true}

// The `##` sections the compiler consumes structurally. Anything else is
// domain prose folded into the persona so it is never dropped.
var capabilityHeadings = map[string]bool{"capabilities": true, "skills": true, "abilities": true}
var procedureHeadings = map[string]bool{"procedures": true, "procedure": true, "workflows": true, "workflow": true, "playbooks": true}

// -- a tiny level-aware heading tree ------------------------------------------
//
// The flat Section codec loses the `##` / `###` nesting the compiler needs, so
// it is rebuilt here.

// headingNode is one markdown heading and its own body prose plus nested child
// headings.
type headingNode struct {
	Level     int
	Title     string
	BodyLines []string
	Children  []*headingNode
}

// Prose is this node's own body, joined and trimmed.
func (n *headingNode) Prose() string {
	return strings.TrimSpace(strings.Join(n.BodyLines, "\n"))
}

// splitFrontmatter peels a leading `---`-fenced YAML-ish frontmatter block off
// the top of a file. Only simple `key: value` lines are read -- enough for a
// centre's name, slug, plane and org context -- and the remaining body is
// returned verbatim. No frontmatter yields an empty mapping and the whole
// text.
func splitFrontmatter(text string) (map[string]string, string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return map[string]string{}, text
	}
	fields := map[string]string{}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return fields, strings.Join(lines[i+1:], "\n")
		}
		if strings.Contains(lines[i], ":") {
			key, value, _ := strings.Cut(lines[i], ":")
			fields[Normalize(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	// An unterminated fence is not frontmatter -- treat the whole file as body.
	return map[string]string{}, text
}

// headingTree parses markdown into (preamble, roots) where each root is a
// heading node carrying its own body prose and nested child headings. Preamble
// is the prose before the first heading.
func headingTree(text string) (string, []*headingNode) {
	var preamble []string
	var roots []*headingNode
	var stack []*headingNode
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		match := compilerHeadingRe.FindStringSubmatch(raw)
		if match == nil {
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				top.BodyLines = append(top.BodyLines, raw)
			} else {
				preamble = append(preamble, raw)
			}
			continue
		}
		node := &headingNode{Level: len(match[1]), Title: strings.TrimSpace(match[2])}
		for len(stack) > 0 && stack[len(stack)-1].Level >= node.Level {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			top := stack[len(stack)-1]
			top.Children = append(top.Children, node)
		} else {
			roots = append(roots, node)
		}
		stack = append(stack, node)
	}
	return strings.TrimSpace(strings.Join(preamble, "\n")), roots
}

// missionAndSections is the centre's mission prose and its top-level sections.
// A single level-1 `#` title carries the mission in its own body and the `##`
// sections as its children; without one, the preamble is the mission and the
// level-2 headings are the sections.
func missionAndSections(text string) (string, []*headingNode) {
	preamble, roots := headingTree(text)
	var levelOnes []*headingNode
	for _, node := range roots {
		if node.Level == 1 {
			levelOnes = append(levelOnes, node)
		}
	}
	if len(levelOnes) == 1 {
		title := levelOnes[0]
		mission := title.Prose()
		if mission == "" {
			mission = preamble
		}
		return mission, title.Children
	}
	var sections []*headingNode
	for _, node := range roots {
		if node.Level >= 2 {
			sections = append(sections, node)
		}
	}
	return preamble, sections
}

var labelSplitRe = regexp.MustCompile(`[\s_-]+`)

// shortLabel abbreviates a centre's name into a short label used for the
// persona and process ("Agentic Finance Command Centre" -> "Finance").
func shortLabel(name string) string {
	var words []string
	for _, word := range labelSplitRe.Split(name, -1) {
		if word == "" || labelNoise[Normalize(word)] {
			continue
		}
		// Drop a trailing acronym in parentheses, e.g. "Finance (AFCC)" -> "Finance".
		if strings.HasPrefix(word, "(") && strings.HasSuffix(word, ")") {
			continue
		}
		words = append(words, word)
	}
	label := strings.TrimSpace(strings.Join(words, " "))
	if label == "" {
		return strings.TrimSpace(name)
	}
	return label
}

// stripMarker returns a body line with any leading bullet/number marker
// removed and trimmed. A blank or marker-only line yields the empty string.
func stripMarker(line string) string {
	stripped := strings.TrimSpace(line)
	if stripped == "" {
		return ""
	}
	if m := bulletRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1])
	}
	if m := numberedRe.FindStringSubmatch(line); m != nil {
		return strings.TrimSpace(m[1])
	}
	return stripped
}

// numberedOrBulleted reads steps from a section body: numbered items first,
// else bullets. Multi-line wrapped items are not expected in a compiled
// procedure, so each matching line is one step.
func numberedOrBulleted(proseLines []string) []string {
	var numbered []string
	for _, line := range proseLines {
		if m := numberedRe.FindStringSubmatch(line); m != nil {
			numbered = append(numbered, strings.TrimSpace(m[1]))
		}
	}
	if len(numbered) > 0 {
		return numbered
	}
	var bulleted []string
	for _, line := range proseLines {
		if m := bulletRe.FindStringSubmatch(line); m != nil {
			bulleted = append(bulleted, strings.TrimSpace(m[1]))
		}
	}
	return bulleted
}

// -- the compiled stack --------------------------------------------------------

// CompiledStack is the result of compiling a command centre: where the stack
// was written, the files produced, and a mapping report naming which centre
// artifact produced each file -- so a reviewer sees nothing was dropped.
type CompiledStack struct {
	Directory string
	Files     []string
	Mapping   map[string]string
	Skills    []string
	Workflows []string
	Knowledge []string
}

// Load loads the compiled stack as a Runtime, exactly as any authored stack
// loads.
func (s *CompiledStack) Load(name string) (*Runtime, error) {
	return LoadRuntime(s.Directory, name)
}

// Summary is a one-line roll-up of what was compiled.
func (s *CompiledStack) Summary() string {
	return fmt.Sprintf("compiled to %s: %d files, %d skills, %d workflows, %d knowledge docs",
		s.Directory, len(s.Files), len(s.Skills), len(s.Workflows), len(s.Knowledge))
}

// capabilityPair is one (skill name, prompt).
type capabilityPair struct{ Name, Prompt string }

// procedurePair is one (workflow name, steps).
type procedurePair struct {
	Name  string
	Steps []string
}

// StackCompiler compiles a single command centre directory into an EAR stack.
//
// Reuses CommandCentre for the centre's name, plane and constitution, then
// compiles the SKILL.md structure and references into the remaining stack
// files.
type StackCompiler struct {
	Centre *CommandCentre
}

// StackCompilerFromDirectory loads the centre at directory and returns a
// StackCompiler over it.
func StackCompilerFromDirectory(directory string) (*StackCompiler, error) {
	centre, err := LoadCommandCentre(directory)
	if err != nil {
		return nil, err
	}
	return &StackCompiler{Centre: centre}, nil
}

// Compile compiles the centre into outputDir and returns a CompiledStack. With
// verify (the default), the written stack is loaded once so any unresolved
// cross-reference fails loudly here rather than at first use -- the loader's
// own contract, applied to compilation.
func (c *StackCompiler) Compile(outputDir string, verify bool) (*CompiledStack, error) {
	if c.Centre == nil || c.Centre.Directory == "" {
		return nil, fmt.Errorf("StackCompiler needs a centre loaded from a directory")
	}
	source := c.Centre.Directory
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return nil, err
	}

	skillText := ""
	if data, err := os.ReadFile(filepath.Join(source, "SKILL.md")); err == nil {
		skillText = string(data)
	}
	frontmatter, body := splitFrontmatter(skillText)
	mission, sections := missionAndSections(body)

	capabilities := readCapabilities(sections)
	procedures := readProcedures(sections)
	folded := foldedProse(sections)

	short := shortLabel(c.Centre.Name)
	personaName := frontmatter["persona"]
	if personaName == "" {
		personaName = short + " Operator"
	}

	stack := &CompiledStack{Directory: outputDir, Mapping: map[string]string{}}
	if err := c.writeSkills(outputDir, capabilities, stack); err != nil {
		return nil, err
	}
	if err := c.writePersona(outputDir, personaName, mission, folded, capabilities, stack); err != nil {
		return nil, err
	}
	if err := c.writePolicy(outputDir, stack); err != nil {
		return nil, err
	}
	if err := c.writeWorkflows(outputDir, procedures, personaName, capabilities, short, stack); err != nil {
		return nil, err
	}
	if err := c.writeProcess(outputDir, short, stack); err != nil {
		return nil, err
	}
	if err := c.writeKnowledge(outputDir, source, stack); err != nil {
		return nil, err
	}
	if err := c.writeTenant(outputDir, frontmatter, stack); err != nil {
		return nil, err
	}
	if err := c.writeMemory(outputDir, short, stack); err != nil {
		return nil, err
	}

	if verify {
		if _, err := stack.Load(""); err != nil {
			return nil, err
		}
	}
	return stack, nil
}

// -- reading the centre --------------------------------------------------------

// readCapabilities reads (skill name, prompt) pairs from a `## Capabilities`
// section's `###` children, or from its bullets when it has no children.
func readCapabilities(sections []*headingNode) []capabilityPair {
	for _, section := range sections {
		if !capabilityHeadings[Normalize(section.Title)] {
			continue
		}
		if len(section.Children) > 0 {
			pairs := make([]capabilityPair, 0, len(section.Children))
			for _, child := range section.Children {
				pairs = append(pairs, capabilityPair{Name: child.Title, Prompt: child.Prose()})
			}
			return pairs
		}
		var pairs []capabilityPair
		for _, bullet := range numberedOrBulleted(section.BodyLines) {
			name, prompt, _ := strings.Cut(bullet, ":")
			name = strings.TrimSpace(name)
			prompt = strings.TrimSpace(prompt)
			if prompt == "" {
				prompt = name
			}
			pairs = append(pairs, capabilityPair{Name: name, Prompt: prompt})
		}
		return pairs
	}
	return nil
}

// readProcedures reads (workflow name, steps) pairs from a `## Procedures`
// section's `###` children.
func readProcedures(sections []*headingNode) []procedurePair {
	for _, section := range sections {
		if !procedureHeadings[Normalize(section.Title)] {
			continue
		}
		var procedures []procedurePair
		for _, child := range section.Children {
			if steps := numberedOrBulleted(child.BodyLines); len(steps) > 0 {
				procedures = append(procedures, procedurePair{Name: child.Title, Steps: steps})
			}
		}
		// A procedures section written as one flat numbered list, no
		// sub-workflows, becomes a single workflow.
		if len(procedures) == 0 {
			if steps := numberedOrBulleted(section.BodyLines); len(steps) > 0 {
				procedures = append(procedures, procedurePair{Name: section.Title + " Workflow", Steps: steps})
			}
		}
		return procedures
	}
	return nil
}

// foldedProse is domain prose from sections the compiler does not consume
// structurally (triggers, scope, notes) -- folded into the persona so nothing
// an author wrote is dropped.
//
// Rendered as plain paragraphs, never as markdown bullets: a bullet in a
// persona's instructions is read by the loader as a *skill reference*, so
// folded content is flattened to sentences to keep it instructions, not
// accidental cross-references.
func foldedProse(sections []*headingNode) string {
	var parts []string
	for _, section := range sections {
		key := Normalize(section.Title)
		if capabilityHeadings[key] || procedureHeadings[key] {
			continue
		}
		var items []string
		for _, line := range section.BodyLines {
			if s := stripMarker(line); s != "" {
				items = append(items, s)
			}
		}
		for _, child := range section.Children {
			if child.Title == "" {
				continue
			}
			item := strings.TrimSpace(fmt.Sprintf("%s: %s", strings.TrimRight(child.Title, "."), child.Prose()))
			item = strings.TrimRight(item, ":")
			items = append(items, item)
		}
		var sentences []string
		for _, item := range items {
			if item == "" {
				continue
			}
			sentences = append(sentences, strings.TrimRight(item, ".")+".")
		}
		body := strings.Join(sentences, " ")
		if body != "" {
			parts = append(parts, strings.TrimRight(section.Title, ":")+": "+body)
		}
	}
	return strings.Join(parts, "\n\n")
}

// -- writing the stack ----------------------------------------------------------

func (c *StackCompiler) writeSkills(out string, capabilities []capabilityPair, stack *CompiledStack) error {
	lines := []string{
		"# Skills", "",
		"Prompts stacked into skills, compiled from the command centre's",
		"capabilities. Each heading names a skill; the prose is the prompt.", "",
	}
	for _, cap := range capabilities {
		prompt := cap.Prompt
		if prompt == "" {
			prompt = "Carry out the " + cap.Name + " capability."
		}
		lines = append(lines, "## "+cap.Name, "", prompt, "")
		stack.Skills = append(stack.Skills, cap.Name)
	}
	return emitCompiled(out, "skills.md", lines, stack, "SKILL.md ## Capabilities")
}

func (c *StackCompiler) writePersona(out, personaName, mission, folded string, capabilities []capabilityPair, stack *CompiledStack) error {
	var parts []string
	if mission != "" {
		parts = append(parts, mission)
	}
	if folded != "" {
		parts = append(parts, folded)
	}
	instructions := strings.Join(parts, "\n\n")
	if instructions == "" {
		instructions = fmt.Sprintf("Operate the %s conservatively and name the decisive factor behind every decision.", c.Centre.Name)
	}
	lines := []string{"# Personas", "", "## " + personaName, "", instructions, ""}
	if len(capabilities) > 0 {
		names := make([]string, len(capabilities))
		for i, cap := range capabilities {
			names[i] = cap.Name
		}
		lines = append(lines, "Skills: "+strings.Join(names, ", "), "")
	}
	return emitCompiled(out, "persona.md", lines, stack, "SKILL.md mission + folded prose")
}

func (c *StackCompiler) writePolicy(out string, stack *CompiledStack) error {
	text := c.Centre.Constitution.ToPolicyMarkdown()
	if err := os.WriteFile(filepath.Join(out, "policy.md"), []byte(text), 0o644); err != nil {
		return err
	}
	stack.Files = append(stack.Files, "policy.md")
	stack.Mapping["policy.md"] = "references/constitutional_rules.md"
	return nil
}

func (c *StackCompiler) writeWorkflows(out string, procedures []procedurePair, personaName string, capabilities []capabilityPair, short string, stack *CompiledStack) error {
	lines := []string{
		"# Workflows", "",
		"Steps stacked into workflows, compiled from the centre's procedures.",
		"Each step is delegated to the centre's persona; the runtime-scoped",
		"constitution in policy.md governs every step.", "",
	}
	if len(procedures) == 0 {
		// A centre with no procedures still runs: one workflow that delegates
		// the whole request to the persona, every capability available to it.
		var steps []string
		for _, cap := range capabilities {
			steps = append(steps, "Apply the "+cap.Name+" capability where the request calls for it.")
		}
		if len(steps) == 0 {
			steps = []string{"Handle the request as the " + personaName + "."}
		}
		procedures = []procedurePair{{Name: short + " Workflow", Steps: steps}}
	}
	for _, proc := range procedures {
		lines = append(lines, "## "+proc.Name, "")
		for i, step := range proc.Steps {
			lines = append(lines, fmt.Sprintf("%d. %s (%s)", i+1, step, personaName))
		}
		lines = append(lines, "")
		stack.Workflows = append(stack.Workflows, proc.Name)
	}
	return emitCompiled(out, "workflow.md", lines, stack, "SKILL.md ## Procedures")
}

func (c *StackCompiler) writeProcess(out, short string, stack *CompiledStack) error {
	workflowNames := stack.Workflows
	if len(workflowNames) == 0 {
		workflowNames = []string{short + " Workflow"}
	}
	lines := []string{
		"# " + short + " Enterprise Runtime", "",
		"Workflows stacked into a process, and the process stacked into the",
		"runtime this file's title names.", "",
		"## " + short + " Operations", "",
		fmt.Sprintf("Runs the %s's procedures end to end.", c.Centre.Name), "",
		"Workflows: " + strings.Join(workflowNames, ", "), "",
	}
	return emitCompiled(out, "process.md", lines, stack, "a process wrapping the workflows")
}

func (c *StackCompiler) writeKnowledge(out, source string, stack *CompiledStack) error {
	references := filepath.Join(source, "references")
	if !fileExists(references) {
		return nil
	}
	knowledgeDir := filepath.Join(out, "knowledge")
	paths, err := filepath.Glob(filepath.Join(references, "*.md"))
	if err != nil {
		return err
	}
	sort.Strings(paths)
	for _, path := range paths {
		name := filepath.Base(path)
		if name == "constitutional_rules.md" {
			continue // compiled to policy.md, not knowledge
		}
		if err := os.MkdirAll(knowledgeDir, 0o755); err != nil {
			return err
		}
		if err := copyFile(path, filepath.Join(knowledgeDir, name)); err != nil {
			return err
		}
		stack.Knowledge = append(stack.Knowledge, name)
	}
	if len(stack.Knowledge) > 0 {
		for _, name := range stack.Knowledge {
			stack.Files = append(stack.Files, "knowledge/"+name)
		}
		stack.Mapping["knowledge/"] = "references/*.md (non-constitutional)"
	}
	return nil
}

func (c *StackCompiler) writeTenant(out string, frontmatter map[string]string, stack *CompiledStack) error {
	org := frontmatter["org"]
	if org == "" {
		org = frontmatter["org id"]
	}
	if org == "" {
		return nil // no org context -> the default tenant, no tenant.md
	}
	name := frontmatter["name"]
	if name == "" {
		name = c.Centre.Name
	}
	lines := []string{"# Tenant", "", "## " + name, "", "Org id: " + org}
	if v := frontmatter["fiscal year start"]; v != "" {
		lines = append(lines, "Fiscal year start: "+v)
	}
	if v := frontmatter["fiscal year end"]; v != "" {
		lines = append(lines, "Fiscal year end: "+v)
	}
	if v := frontmatter["timezone"]; v != "" {
		lines = append(lines, "Timezone: "+v)
	}
	lines = append(lines, "")
	return emitCompiled(out, "tenant.md", lines, stack, "SKILL.md frontmatter org context")
}

func (c *StackCompiler) writeMemory(out, short string, stack *CompiledStack) error {
	lines := []string{
		"# Memory & Strategy", "",
		"The compiled centre's operating strategy, in plain English.", "",
		"## Reasoning Audit Trail", "",
		"Log every reasoning step -- each policy judgment with its rationale,",
		"process discovery, deliberation and explanation -- to `.ear/reasoning.md`,",
		"append-only across sessions, so the whole centre writes to one spine.", "",
		"## Skills Discovery", "",
		"Rank processes by reading their descriptions against the intent, most",
		"relevant first, and prefer a single best-fit process over a broad sweep.", "",
	}
	if len(stack.Knowledge) > 0 {
		lines = append(lines, "## Knowledge", "",
			fmt.Sprintf("The reference material the Librarian may consult and cite while the %s runtime reasons; sources resolve relative to this stack directory.", short), "")
		for _, name := range stack.Knowledge {
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			label := strings.ReplaceAll(Normalize(stem), "-", " ")
			lines = append(lines, fmt.Sprintf("- %s: `knowledge/%s`", label, name))
		}
		lines = append(lines, "")
	}
	return emitCompiled(out, "memory.md", lines, stack, "operating strategy")
}

func emitCompiled(out, filename string, lines []string, stack *CompiledStack, mapping string) error {
	text := strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
	if err := os.WriteFile(filepath.Join(out, filename), []byte(text), 0o644); err != nil {
		return err
	}
	stack.Files = append(stack.Files, filename)
	if stack.Mapping == nil {
		stack.Mapping = map[string]string{}
	}
	stack.Mapping[filename] = mapping
	return nil
}

// CompileCommandCentre compiles the command centre at directory into an EAR
// stack at outputDir. The one-call entry point over StackCompiler.
func CompileCommandCentre(directory, outputDir string, verify bool) (*CompiledStack, error) {
	compiler, err := StackCompilerFromDirectory(directory)
	if err != nil {
		return nil, err
	}
	return compiler.Compile(outputDir, verify)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
