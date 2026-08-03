package ear

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Enterprise AGI -- binding acc-skills' constitutional command centres onto
// EAR's execution substrate.
//
// Two substrates already exist. EAR is the *execution* substrate: the
// declarative, English-authored stack Intent -> Skill -> Persona -> Workflow ->
// Process -> Policy -> Runtime -> Reasoner, where the Governor is the one gate a
// cycle clears before anything runs. acc-skills is the *constitutional*
// substrate: thirteen command centres, each carrying a constitution
// (references/constitutional_rules.md), deterministic machinery, persistent
// state (state/*.json), and an append-only ledger (state/audit_trail.jsonl).
//
// This file is the binding between them:
//
//   - Constitutions become policies. Each rule in a centre's constitutional
//     rules compiles to an EAR Policy: the rule's prose is the statement an LLM
//     judges, any mechanically checkable clause is the policy's deterministic
//     fallback expression, and the rule's declared scope becomes the policy's
//     attachment point. Nothing an author wrote is dropped.
//   - AGCC's verdict vocabulary maps onto the one policy gate. A constitutional
//     rule carries the verdict that applies when it triggers (HALT, DEFER,
//     ESCALATE, CONSTRAIN, EXECUTE_WITH_ADVISORY), translated onto governance
//     behaviour: HALT is a hard, unwaivable block; DEFER/ESCALATE park the
//     cycle for a human; advisory verdicts ride the reasoning log rather than
//     block. Enforcement flows through the same choke point everything else
//     does -- there is no private governance path.
//   - State sits behind one store abstraction. CommandCentreBackend exposes a
//     centre's state/*.json through EAR's CatalogueBackend interface.

// The three planes a command centre attaches to. A plane is a binding
// contract, not a deployment boundary. The governance plane governs the other
// two, including the cognitive plane's self-modification loop.
const (
	PlaneGovernance  = "governance"
	PlaneOperational = "operational"
	PlaneCognitive   = "cognitive"
)

// commandCentreEntry is one of the thirteen command centres' plane and title.
type commandCentreEntry struct {
	Plane string
	Title string
}

// commandCentres are the thirteen command centres, each assigned to a plane by
// function. Keys are the acc-skills directory slugs.
var commandCentres = map[string]commandCentreEntry{
	// Governance plane -- binds to Governor, Policy, approval, identity.
	"agcc":   {PlaneGovernance, "Agentic Governance Command Centre"},
	"atc":    {PlaneGovernance, "Adversarial Testing Command Centre"},
	"aecc":   {PlaneGovernance, "Agent Envelope & Certification Command Centre"},
	"aawdfc": {PlaneGovernance, "Agentic Workflow Design & Formation Command Centre"},
	// Operational plane -- binds to Persona, Workflow, Process, Store, Tenant.
	"afcc":  {PlaneOperational, "Agentic Finance Command Centre"},
	"hrcc":  {PlaneOperational, "Agentic HR Command Centre"},
	"taic":  {PlaneOperational, "Talent Acquisition & Intelligence Command Centre"},
	"algcc": {PlaneOperational, "Agentic Logistics Command Centre"},
	"arcc":  {PlaneOperational, "Agentic Relationships Command Centre"},
	"aitcc": {PlaneOperational, "Agentic IT Operations Command Centre"},
	// Cognitive plane -- binds to Learner, Knowledge, Experience, evolution.
	"alcc": {PlaneCognitive, "Agentic Learning Command Centre"},
	"akc":  {PlaneCognitive, "Agentic Knowledge Command Centre"},
	"arc":  {PlaneCognitive, "Agentic Reasoning Command Centre"},
}

// centreSlug folds a name the same way a command-centre directory slug is
// matched: normalized, with separators stripped.
func centreSlug(name string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(Normalize(name))
}

// PlaneOf is the plane a command centre belongs to, by its acc-skills slug. An
// unknown centre defaults to the operational plane rather than failing -- a new
// centre is operational until the framework assigns it otherwise.
func PlaneOf(slug string) string {
	if entry, ok := commandCentres[centreSlug(slug)]; ok {
		return entry.Plane
	}
	return PlaneOperational
}

// -- verdicts -----------------------------------------------------------------

// AGCC's verdict vocabulary, mapped onto the EAR policy gate.
//
//	Verdict                 EAR gate behaviour
//	EXECUTE                 rule never constrains (advisory no-op)
//	EXECUTE_WITH_ADVISORY   passes; advisory appended to the log
//	CONSTRAIN               passes; advisory (context mutation is a later phase)
//	DEFER                   parks pending a human verdict
//	ESCALATE                parks, and escalates after a declared period
//	HALT                    hard, unwaivable violation; cycle refused
//
// HALT, DEFER and ESCALATE are *blocking* verdicts: they compile to policies
// attached to the runtime and genuinely enforced. The advisory verdicts compile
// too -- nothing in the constitution is dropped -- but at bind time they are
// recorded on the reasoning log rather than gated, because EAR's gate today has
// two outcomes (block or park), not three.
const (
	VerdictExecute              = "EXECUTE"
	VerdictExecuteWithAdvisory  = "EXECUTE_WITH_ADVISORY"
	VerdictConstrain            = "CONSTRAIN"
	VerdictDefer                = "DEFER"
	VerdictEscalateConstitution = "ESCALATE"
	VerdictHalt                 = "HALT"
)

var verdictParking = map[string]bool{VerdictDefer: true, VerdictEscalateConstitution: true}
var verdictBlocking = map[string]bool{VerdictHalt: true, VerdictDefer: true, VerdictEscalateConstitution: true}

var verdictAliases = map[string]string{
	"execute":               VerdictExecute,
	"proceed":               VerdictExecute,
	"allow":                 VerdictExecute,
	"advisory":              VerdictExecuteWithAdvisory,
	"execute_with_advisory": VerdictExecuteWithAdvisory,
	"warn":                  VerdictExecuteWithAdvisory,
	"constrain":             VerdictConstrain,
	"cap":                   VerdictConstrain,
	"defer":                 VerdictDefer,
	"approve":               VerdictDefer,
	"approval":              VerdictDefer,
	"escalate":              VerdictEscalateConstitution,
	"review":                VerdictEscalateConstitution,
	"halt":                  VerdictHalt,
	"block":                 VerdictHalt,
	"stop":                  VerdictHalt,
	"deny":                  VerdictHalt,
}

// ReadVerdict reads a rule's declared Verdict tolerantly -- case- and
// punctuation-insensitively, accepting a few natural spellings. An absent
// verdict defaults to HALT: a constitutional rule with no stated consequence is
// a hard constraint, never a silent pass. An unreadable verdict errors loudly --
// a governance hole, not a default.
func ReadVerdict(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return VerdictHalt, nil
	}
	folded := strings.NewReplacer(" ", "_", "-", "_").Replace(Normalize(value))
	if verdict, ok := verdictAliases[folded]; ok {
		return verdict, nil
	}
	return "", fmt.Errorf("unreadable Verdict %q -- write one of EXECUTE, EXECUTE_WITH_ADVISORY, CONSTRAIN, DEFER, ESCALATE, HALT", value)
}

// VerdictBlocks reports whether a violation under this verdict stops the cycle
// (as a hard block or a parked approval), rather than only advising.
func VerdictBlocks(verdict string) bool { return verdictBlocking[verdict] }

// VerdictParks reports whether a violation parks for a human verdict rather
// than blocking outright.
func VerdictParks(verdict string) bool { return verdictParking[verdict] }

// -- constitutional rules -----------------------------------------------------

// ruleIDRe matches a rule id at the head of a heading: "CR-AG01", "CR-FIN-02",
// "AG7", etc.
var ruleIDRe = regexp.MustCompile(`^\s*([A-Za-z]{1,6}[-_]?[A-Za-z0-9]{0,6}[-_]?\d{1,3})\b[\s.:\-—–]*`)

// splitIDAndTitle splits a rule heading into (ruleID, title). "CR-AG01 --
// Irreversible actions require authorization" -> ("CR-AG01", "Irreversible
// actions require authorization"). A heading with no recognizable id keeps the
// whole heading as the title and has an empty id.
func splitIDAndTitle(heading string) (string, string) {
	loc := ruleIDRe.FindStringSubmatchIndex(heading)
	if loc == nil {
		return "", strings.TrimSpace(heading)
	}
	ruleID := heading[loc[2]:loc[3]]
	title := strings.TrimSpace(strings.TrimLeft(heading[loc[1]:], "-—–:. \t"))
	if title == "" {
		title = strings.TrimSpace(heading)
	}
	return ruleID, title
}

// ConstitutionalRule is one rule from a command centre's constitution, and its
// compilation to an EAR Policy.
//
// The heading names the rule (CR-AG01 -- <title>); the prose beneath is the
// statement an LLM judges. Recognized fields translate the rule's governance
// metadata onto EAR's policy vocabulary:
//
//	Verdict:      HALT | DEFER | ESCALATE | CONSTRAIN | EXECUTE_WITH_ADVISORY
//	Fallback:     a deterministic boolean expression (offline enforcement)
//	Applies to:   runtime | tools | <workflow name>   (the policy's scope)
//	Rank:         constitutional priority (lower prevails in conflict)
//	Escalate:     when a parked (ESCALATE) rule escalates, e.g. "after 1 day"
type ConstitutionalRule struct {
	RuleID             string
	Title              string
	Statement          string
	Verdict            string
	FallbackExpression string
	Scope              string
	Rank               *int
	Escalation         string
}

// PolicyName is the name this rule's policy carries on the audit trail -- the
// id and title together, so a governance stop names the exact constitutional
// rule that produced it.
func (r ConstitutionalRule) PolicyName() string {
	if r.RuleID != "" && r.Title != "" {
		return r.RuleID + " · " + r.Title
	}
	if r.RuleID != "" {
		return r.RuleID
	}
	return r.Title
}

// ToPolicy compiles this rule to an EAR Policy. The verdict decides the gate: a
// parking verdict (DEFER/ESCALATE) sets ApprovalRequired so a violation parks
// for a human; ESCALATE also carries the escalation deadline; HALT and the
// advisory verdicts leave the policy ungated (a HALT violation blocks; an
// advisory one is recorded by the binding rather than attached as a gate).
func (r ConstitutionalRule) ToPolicy() (*Policy, error) {
	parks := VerdictParks(r.Verdict)
	escalation := ""
	if r.Verdict == VerdictEscalateConstitution {
		escalation = r.Escalation
	}
	var escalationDays *float64
	if escalation != "" {
		days, ok := daysInProse(escalation)
		if !ok {
			return nil, fmt.Errorf("rule %q declares Escalate %q but no readable period -- write 'Escalate: after 1 day'",
				r.PolicyName(), escalation)
		}
		escalationDays = &days
	}
	return &Policy{
		Name:               r.PolicyName(),
		Statement:          r.Statement,
		FallbackExpression: r.FallbackExpression,
		ApprovalRequired:   parks,
		Escalation:         escalation,
		EscalationDays:     escalationDays,
	}, nil
}

// ToPolicySection renders this rule as one policy.md section -- the exact shape
// the loader reads back, "Applies to:" included. Round-tripping a constitution
// through this and the loader yields the same policies ToPolicy builds.
func (r ConstitutionalRule) ToPolicySection() string {
	lines := []string{"## " + r.PolicyName(), ""}
	if r.FallbackExpression != "" {
		lines = append(lines, "Fallback: "+r.FallbackExpression)
	}
	if VerdictParks(r.Verdict) {
		lines = append(lines, "Approval: required")
	}
	if r.Verdict == VerdictEscalateConstitution && r.Escalation != "" {
		lines = append(lines, "Escalate: "+r.Escalation)
	}
	lines = append(lines, "Applies to: "+orDefault(r.Scope, "runtime"))
	lines = append(lines, "")
	// The verdict and rank ride as a leading note in the statement so a
	// compiled policy.md still reads as the constitution it came from.
	provenance := "[" + r.Verdict
	if r.Rank != nil {
		provenance += fmt.Sprintf(", rank %d", *r.Rank)
	}
	provenance += "]"
	if r.Statement != "" {
		lines = append(lines, provenance+" "+r.Statement)
	} else {
		lines = append(lines, provenance)
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n"
}

// -- the constitution -----------------------------------------------------------

var constitutionFieldKeys = []string{
	"verdict", "fallback", "fallback expression", "applies to", "applies", "scope", "rank", "escalate", "escalation",
}

// Constitution is a command centre's constitution -- its
// references/constitutional_rules.md, parsed into ConstitutionalRules and
// compilable to EAR policies.
//
// Parsed with EAR's own Section codec (the same one every stacked file uses):
// each `##` heading is a rule, its prose the statement, its recognized fields
// the governance metadata. The document's own preamble (the constitution's
// summary) is kept but is not a rule.
type Constitution struct {
	Centre   string
	Preamble string
	Rules    []ConstitutionalRule
}

// ConstitutionFromMarkdown parses a constitution document.
func ConstitutionFromMarkdown(text, centre string) Constitution {
	doc := ParseDocument(text)
	var rules []ConstitutionalRule
	for _, section := range doc.Sections {
		body := section.StructuredBody(constitutionFieldKeys...)
		var statementParts []string
		if body.Prose != "" {
			statementParts = append(statementParts, body.Prose)
		}
		for _, bullet := range body.Bullets {
			statementParts = append(statementParts, "- "+bullet)
		}
		ruleID, title := splitIDAndTitle(section.Name)
		var rank *int
		if rankText := body.Field("rank"); rankText != "" {
			if digits := firstDigitsRun(rankText); digits != "" {
				if n, err := strconv.Atoi(digits); err == nil {
					rank = &n
				}
			}
		}
		verdict, err := ReadVerdict(body.Field("verdict"))
		if err != nil {
			verdict = VerdictHalt
		}
		rules = append(rules, ConstitutionalRule{
			RuleID:             ruleID,
			Title:              title,
			Statement:          strings.Join(statementParts, "\n"),
			Verdict:            verdict,
			FallbackExpression: body.Field("fallback", "fallback expression"),
			Scope:              orDefault(body.Field("applies to", "applies", "scope"), "runtime"),
			Rank:               rank,
			Escalation:         body.Field("escalate", "escalation"),
		})
	}
	preamble := doc.Preamble
	if preamble == "" {
		preamble = doc.Title
	}
	return Constitution{Centre: centre, Preamble: preamble, Rules: rules}
}

// ConstitutionFromDirectory reads a centre's
// references/constitutional_rules.md. A centre with no constitution file
// yields an empty Constitution rather than failing -- not every operational
// centre carries constitutional rules.
func ConstitutionFromDirectory(directory, centre string) (Constitution, error) {
	if centre == "" {
		centre = filepath.Base(directory)
	}
	path := filepath.Join(directory, "references", "constitutional_rules.md")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Constitution{Centre: centre}, nil
		}
		return Constitution{}, err
	}
	return ConstitutionFromMarkdown(string(data), centre), nil
}

// Policies is every rule compiled to an EAR Policy, in constitutional order --
// ranked rules first (lower rank prevails), then declared order.
func (c Constitution) Policies() ([]*Policy, error) {
	var policies []*Policy
	for _, rule := range c.ordered() {
		policy, err := rule.ToPolicy()
		if err != nil {
			return nil, err
		}
		policies = append(policies, policy)
	}
	return policies, nil
}

func (c Constitution) ordered() []ConstitutionalRule {
	ranked := append([]ConstitutionalRule{}, c.Rules...)
	sort.SliceStable(ranked, func(i, j int) bool {
		return rankOrDefault(ranked[i].Rank) < rankOrDefault(ranked[j].Rank)
	})
	return ranked
}

func rankOrDefault(rank *int) int {
	if rank == nil {
		return 10_000
	}
	return *rank
}

// ToPolicyMarkdown renders the whole constitution as a policy.md stack file the
// existing loader reads unchanged. This is the compilation the framework's
// invariant demands: a constitution is not advisory prose, it is enforceable
// governance, and the bridge between the two is a markdown file an author can
// read, diff and review.
func (c Constitution) ToPolicyMarkdown() string {
	title := "# " + orDefault(c.Centre, "Command Centre") + " Constitution -- compiled policy"
	parts := []string{title, ""}
	if c.Preamble != "" {
		parts = append(parts, c.Preamble, "")
	}
	for _, rule := range c.ordered() {
		parts = append(parts, rule.ToPolicySection())
	}
	return strings.TrimRight(strings.Join(parts, "\n"), "\n") + "\n"
}

// -- state: one centre's state/ directory behind CatalogueBackend ------------

var slugUnsafeUnderscore = regexp.MustCompile(`[^a-z0-9]+`)

// centreStateSlug folds a name into the underscore-separated slug acc-skills'
// state/*.json files use.
func centreStateSlug(name string) string {
	slug := strings.Trim(slugUnsafeUnderscore.ReplaceAllString(Normalize(name), "_"), "_")
	if slug == "" {
		return "unnamed"
	}
	return slug
}

// AuditTrailFilename is the centre's append-only ledger filename -- deliberately
// not a catalogue entry: it is not state, it folds onto EAR's audit spine
// (CommandCentre.MirrorAudit) rather than being adapted here.
const AuditTrailFilename = "audit_trail.jsonl"

// CommandCentreBackend exposes a command centre's state/*.json through EAR's
// CatalogueBackend interface -- the one store abstraction, satisfied
// structurally so a centre's state is addressable the same way every other
// catalogue is.
//
// This is an adapter: the JSON files stay the source of truth and acc-skills is
// unchanged.
type CommandCentreBackend struct {
	Directory string
}

func (b CommandCentreBackend) stateDir() string { return filepath.Join(b.Directory, "state") }

func (b CommandCentreBackend) path(name string) string {
	return filepath.Join(b.stateDir(), centreStateSlug(name)+".json")
}

// match resolves a name to an existing file case- and punctuation-insensitively,
// like every cross-reference in the stack. "" when nothing matches.
func (b CommandCentreBackend) match(name string) string {
	target := b.path(name)
	if _, err := os.Stat(target); err == nil {
		return target
	}
	wanted := centreStateSlug(name)
	entries, err := os.ReadDir(b.stateDir())
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ".json")
		if centreStateSlug(stem) == wanted {
			return filepath.Join(b.stateDir(), entry.Name())
		}
	}
	return ""
}

// List returns the catalogued state entries, sorted, excluding the audit
// ledger.
func (b CommandCentreBackend) List() ([]string, error) {
	entries, err := os.ReadDir(b.stateDir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") || entry.Name() == AuditTrailFilename {
			continue
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".json"))
	}
	sort.Strings(names)
	return names, nil
}

// Exists reports whether name is catalogued.
func (b CommandCentreBackend) Exists(name string) (bool, error) {
	return b.match(name) != "", nil
}

// Read returns a catalogued entry's contents, failing loudly with what is
// catalogued when a name is absent.
func (b CommandCentreBackend) Read(name string) (string, error) {
	path := b.match(name)
	if path == "" {
		known, _ := b.List()
		catalogued := strings.Join(known, ", ")
		if catalogued == "" {
			catalogued = "none"
		}
		return "", fmt.Errorf("%q is not in %s -- known: %s", name, b.stateDir(), catalogued)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Write upserts a catalogued entry.
func (b CommandCentreBackend) Write(name, text string) error {
	if err := os.MkdirAll(b.stateDir(), 0o755); err != nil {
		return err
	}
	path := b.match(name)
	if path == "" {
		path = b.path(name)
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

// Delete removes a catalogued entry. Deleting one that is not there is not an
// error.
func (b CommandCentreBackend) Delete(name string) error {
	path := b.match(name)
	if path == "" {
		return nil
	}
	return os.Remove(path)
}

// ReadJSON reads a centre's state parsed as JSON -- the shape acc-skills'
// scripts read and write it in.
func (b CommandCentreBackend) ReadJSON(name string) (any, error) {
	text, err := b.Read(name)
	if err != nil {
		return nil, err
	}
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return nil, err
	}
	return value, nil
}

// WriteJSON writes value to a centre's state as indented JSON.
func (b CommandCentreBackend) WriteJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return b.Write(name, string(data)+"\n")
}

// AuditTrailPath is the centre's append-only ledger -- read to fold onto EAR's
// one audit spine, never adapted as state.
func (b CommandCentreBackend) AuditTrailPath() string {
	return filepath.Join(b.stateDir(), AuditTrailFilename)
}

// -- the command centre, and binding it onto a runtime ------------------------

// Binding is the result of binding a command centre onto a runtime: which
// constitutional policies were attached and enforced, which advisory rules were
// recorded rather than gated, and any governance-plane specialization the
// centre carries (AECC envelope enforcement, an ATC adversarial hook, and so
// on). Returned so a caller (and the audit trail) sees exactly what the binding
// did.
type Binding struct {
	Centre     string
	Plane      string
	Enforced   []*Policy
	Advisories []ConstitutionalRule

	EnvelopeRegistry  *EnvelopeRegistry
	EnvelopePolicy    *Policy
	AdversarialReview *AdversarialReview
	KnowledgeGate     *KnowledgeGate
	EpistemicAuditor  *EpistemicAuditor
	LegitimacyGate    *LegitimacyGate
	LearningLoop      *LearningLoop
	Coder             *Coder
}

// Summary is a one-line roll-up of what the binding did.
func (b Binding) Summary() string {
	line := fmt.Sprintf("%s (%s plane): %d enforced, %d advisory", b.Centre, b.Plane, len(b.Enforced), len(b.Advisories))
	var extras []string
	if b.EnvelopePolicy != nil && b.EnvelopeRegistry != nil {
		extras = append(extras, fmt.Sprintf("envelope enforcement (%d agents)", b.EnvelopeRegistry.count()))
	}
	if b.AdversarialReview != nil {
		extras = append(extras, "adversarial review hook")
	}
	if len(extras) > 0 {
		line += " + " + strings.Join(extras, ", ")
	}
	return line
}

// count is the number of live envelopes, for the binding summary.
func (r *EnvelopeRegistry) count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.envelopes)
}

// CommandCentre is one acc-skills command centre, loaded and bindable onto an
// EAR runtime. Its constitution becomes enforceable policies, its state sits
// behind the store abstraction, and its ledger folds onto the one audit spine.
//
// Load a centre from its directory with LoadCommandCentre, then Bind to attach
// its constitution as governance the runtime enforces through the Governor --
// the same choke point every other intent clears.
type CommandCentre struct {
	Slug         string
	Name         string
	Plane        string
	Constitution Constitution
	State        CommandCentreBackend
	Directory    string
}

// LoadCommandCentre loads one command centre from its directory.
func LoadCommandCentre(directory string) (*CommandCentre, error) {
	slug := centreSlug(filepath.Base(directory))
	entry, known := commandCentres[slug]
	name := readCentreName(directory)
	if name == "" {
		if known {
			name = entry.Title
		} else {
			name = strings.ToUpper(filepath.Base(directory))
		}
	}
	constitution, err := ConstitutionFromDirectory(directory, name)
	if err != nil {
		return nil, err
	}
	return &CommandCentre{
		Slug:         filepath.Base(directory),
		Name:         name,
		Plane:        PlaneOf(filepath.Base(directory)),
		Constitution: constitution,
		State:        CommandCentreBackend{Directory: directory},
		Directory:    directory,
	}, nil
}

// readCentreName reads the centre's display name from its SKILL.md -- a
// YAML-ish "name:" field or the first "#" heading. Absent, the caller falls
// back to the framework's title or the slug.
func readCentreName(directory string) string {
	data, err := os.ReadFile(filepath.Join(directory, "SKILL.md"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		stripped := strings.TrimSpace(line)
		lower := strings.ToLower(stripped)
		if strings.HasPrefix(lower, "name:") {
			_, value, _ := strings.Cut(stripped, ":")
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
		if strings.HasPrefix(stripped, "# ") {
			return strings.TrimSpace(stripped[2:])
		}
	}
	return ""
}

// Bind attaches this centre's constitution onto rt as enforceable governance.
// Blocking-verdict rules (HALT/DEFER/ESCALATE) become policies at their
// declared scope -- runtime-wide, tool-scoped, or attached to a named workflow
// -- and are enforced through the Governor. Advisory-verdict rules are recorded
// on the runtime's reasoning log rather than gated (EAR's gate blocks or parks;
// it does not advise), so nothing in the constitution is dropped and every rule
// is on the record.
//
// Returns a Binding naming what was enforced and what was advised.
func (c *CommandCentre) Bind(rt *Runtime) (*Binding, error) {
	binding := &Binding{Centre: c.Name, Plane: c.Plane}
	for _, rule := range c.Constitution.ordered() {
		if VerdictBlocks(rule.Verdict) {
			policy, err := rule.ToPolicy()
			if err != nil {
				return nil, err
			}
			attachPolicy(rt, policy, rule.Scope)
			binding.Enforced = append(binding.Enforced, policy)
			c.record(rt, rule, fmt.Sprintf("attached (%s, scope: %s)", rule.Verdict, orDefault(rule.Scope, "runtime")))
		} else {
			binding.Advisories = append(binding.Advisories, rule)
			c.record(rt, rule, fmt.Sprintf("advisory (%s)", rule.Verdict))
		}
	}
	c.bindSpecializations(rt, binding)
	return binding, nil
}

// bindSpecializations attaches the governance-plane bindings a centre carries
// beyond its constitution. AECC contributes capability-envelope enforcement: a
// runtime-scope policy gating every agent-initiated cycle on the acting agent's
// live envelope. ATC contributes the adversarial-review hook. Both are
// additive -- the constitution has already bound above.
func (c *CommandCentre) bindSpecializations(rt *Runtime, binding *Binding) {
	slug := centreSlug(c.Slug)
	switch slug {
	case "aecc":
		if exists, _ := c.State.Exists("authority_envelopes"); exists {
			registry := &EnvelopeRegistry{Backend: c.State, StateName: "authority_envelopes", Log: rt.ReasoningLog}
			_ = registry.Load()
			binding.EnvelopeRegistry = registry
			binding.EnvelopePolicy = EnforceEnvelopes(rt, registry, "")
			// Reachable on the runtime so operators and the ATC hook can
			// consult (and transition) it.
			rt.EnvelopeRegistry = registry
		}
	case "atc":
		review := &AdversarialReview{}
		binding.AdversarialReview = review
		rt.AdversarialReviewHook = review
	case "akc":
		gate := NewKnowledgeGate()
		if declared, ok := c.declaredNumber("sources", "admission_threshold"); ok {
			gate.Threshold = declared
		}
		binding.KnowledgeGate = gate
		rt.KnowledgeGate = gate
	case "arc":
		auditor := &EpistemicAuditor{}
		if declared, ok := c.declaredNumber("patterns", "escalation_threshold"); ok {
			auditor.EscalateThreshold = int(declared)
		}
		binding.EpistemicAuditor = auditor
		rt.EpistemicAuditor = auditor
	case "aawdfc":
		gate := &LegitimacyGate{}
		binding.LegitimacyGate = gate
		rt.LegitimacyGate = gate
		// AAWDFC governs workflow *and* code formation: it brings the governed
		// self-coder online (beyond-suspicion review required), so a bound
		// governance plane is what lets the runtime write code for itself --
		// through the legitimacy gate and the Evolver.
		coder := NewCoder()
		binding.Coder = coder
		rt.Coder = coder
	case "alcc":
		loop := &LearningLoop{}
		binding.LearningLoop = loop
		rt.LearningLoop = loop
	}
}

// declaredNumber is a number the centre declares in its own state, or (0,
// false) when the centre declared none -- so a threshold that shapes a decision
// comes from the author, not a code constant. Absent state or a bad value reads
// as "not declared", never a guess.
func (c *CommandCentre) declaredNumber(stateName, key string) (float64, bool) {
	exists, err := c.State.Exists(stateName)
	if err != nil || !exists {
		return 0, false
	}
	value, err := c.State.ReadJSON(stateName)
	if err != nil {
		return 0, false
	}
	data, ok := value.(map[string]any)
	if !ok {
		return 0, false
	}
	raw, ok := data[key]
	if !ok {
		return 0, false
	}
	switch n := raw.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	}
	return 0, false
}

// attachPolicy attaches a compiled policy at its declared scope. Runtime and
// tool scopes bind directly; a named scope binds to a matching workflow if the
// runtime carries one, and otherwise falls back to runtime scope (a workflow
// that does not exist yet is not a reason to silently drop a constitutional
// rule).
func attachPolicy(rt *Runtime, policy *Policy, scope string) {
	lowered := Normalize(orDefault(scope, "runtime"))
	if toolScopes[lowered] {
		rt.ToolPolicies = append(rt.ToolPolicies, policy)
		return
	}
	if runtimeScopes[lowered] || strings.Contains(lowered, "runtime") {
		rt.AddPolicy(policy)
		return
	}
	for _, process := range rt.Processes {
		for _, workflow := range process.Workflows {
			if Normalize(workflow.Name) == lowered {
				workflow.AddPolicy(policy)
				return
			}
		}
	}
	rt.AddPolicy(policy)
}

func (c *CommandCentre) record(rt *Runtime, rule ConstitutionalRule, output string) {
	if rt == nil || rt.ReasoningLog == nil {
		return
	}
	rt.ReasoningLog.Record(Record{
		Stage: "policy",
		Inputs: map[string]any{
			"command_centre":      orDefault(rule.RuleID, rule.Title),
			"constitutional_rule": rule.PolicyName(),
			"verdict":             rule.Verdict,
		},
		Output:    output,
		Rationale: rule.Statement,
	})
}

// MirrorAudit folds this centre's existing state/audit_trail.jsonl onto EAR's
// one audit spine -- each ledger line recorded through the runtime's reasoning
// log, so a centre's private history joins the single auditable trail rather
// than staying a separate ledger. Returns how many lines were folded. A centre
// with no prior ledger folds nothing.
//
// The centre's own ledger is left untouched; this only *mirrors* it onto the
// spine so future audit lives in one place.
func (c *CommandCentre) MirrorAudit(rt *Runtime) (int, error) {
	if rt == nil || rt.ReasoningLog == nil {
		return 0, nil
	}
	path := c.State.AuditTrailPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	folded := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			entry = map[string]any{"raw": line}
		}
		output := "ledger entry"
		if v, ok := entry["action"].(string); ok && v != "" {
			output = v
		} else if v, ok := entry["event"].(string); ok && v != "" {
			output = v
		}
		rationale := ""
		if v, ok := entry["rationale"].(string); ok {
			rationale = v
		} else if v, ok := entry["reason"].(string); ok {
			rationale = v
		}
		rt.ReasoningLog.Record(Record{
			Stage:     "audit",
			Inputs:    map[string]any{"command_centre": c.Name, "ledger_entry": entry},
			Output:    output,
			Rationale: rationale,
		})
		folded++
	}
	return folded, nil
}

// LoadCommandCentres loads every command centre under an acc-skills root -- one
// per subdirectory that carries a constitution or a SKILL.md. Keyed by the
// centre's directory slug.
func LoadCommandCentres(root string) (map[string]*CommandCentre, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	centres := map[string]*CommandCentre{}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		dir := filepath.Join(root, name)
		hasConstitution := fileExists(filepath.Join(dir, "references", "constitutional_rules.md"))
		hasSkill := fileExists(filepath.Join(dir, "SKILL.md"))
		if !hasConstitution && !hasSkill {
			continue
		}
		centre, err := LoadCommandCentre(dir)
		if err != nil {
			return nil, err
		}
		centres[name] = centre
	}
	return centres, nil
}

// BindCommandCentres binds a set of command centres onto a runtime, governance
// plane first -- the governance plane governs the others, so its constitution
// attaches before anything it governs. Returns one Binding per centre.
func BindCommandCentres(rt *Runtime, centres map[string]*CommandCentre) ([]*Binding, error) {
	order := map[string]int{PlaneGovernance: 0, PlaneOperational: 1, PlaneCognitive: 2}
	ordered := make([]*CommandCentre, 0, len(centres))
	for _, centre := range centres {
		ordered = append(ordered, centre)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return planeOrder(order, ordered[i].Plane) < planeOrder(order, ordered[j].Plane)
	})
	var bindings []*Binding
	for _, centre := range ordered {
		binding, err := centre.Bind(rt)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, binding)
	}
	return bindings, nil
}

func planeOrder(order map[string]int, plane string) int {
	if n, ok := order[plane]; ok {
		return n
	}
	return 3
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func firstDigitsRun(s string) string {
	var b strings.Builder
	seen := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
			seen = true
		} else if seen {
			break
		}
	}
	return b.String()
}
