package ear

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Journey -- durable, resumable, step-wise execution of the stack, native to the
// runtime: what workflow platforms provide as checkpointed graphs, EAR provides
// as a markdown file.
//
// A Journey walks the authored stack one step at a time for one intent. Each leg
// is a **full governed cycle** on the runtime -- the Governor (approval gates
// included), tools, the trail and memory all apply per leg -- carrying the
// overall intent and the earlier legs' conclusions forward. After every leg the
// state is written to its markdown file, so a crash mid-journey loses at most the
// leg in flight: a fresh runtime resumes exactly where the record ends.
//
// Control flow is authored in prose, judged at runtime: Routes (a routing
// judgment picks the next authored step -- jump, continue, or conclude, never
// inventing one, with a per-step revisit budget against runaway loops); Retries
// (a leg whose cycle raises is retried within the declared budget, exhaustion
// ends the journey FAILED); and Events (external signals as markdown whose
// Context bullets merge on resume, consumed once each).
//
// Governance shapes the walk: a hard block ends the journey (BLOCKED), an
// approval gate parks it (PENDING APPROVAL) until run is called again with a
// verdict; a completed journey replays nothing. A journey refuses to resume over
// a stack whose steps no longer match the legs it already walked.

const (
	journeyCompleted  = "completed"
	journeyInProgress = "in progress"
	journeyBlocked    = "BLOCKED"
	journeyPending    = "PENDING APPROVAL"
	journeyFailed     = "FAILED"
	journeyEscalated  = "ESCALATED"
)

// revisitBudget bounds how many times routing may walk any single authored step
// before a jump back to it is refused -- loops are legal, runaway loops are not.
const revisitBudget = 3

const parkedTimeFormat = "2006-01-02T15:04:05Z"

var (
	journeyConcludeWords = map[string]bool{"conclude": true, "concluded": true, "done": true, "end": true, "finish": true, "finished": true, "stop": true, "complete": true}
	journeyContinueWords = map[string]bool{"next": true, "continue": true, "proceed": true, "order": true, "forward": true, "": true}
)

// Leg is one walked leg of a journey: which authored step it walked, what, and
// how it ended.
type Leg struct {
	Number      int
	Workflow    string
	Instruction string
	Decision    string
	Status      string
	Step        int
}

// Journey is a durable walk of the authored stack, one governed cycle per leg,
// its state a markdown file.
type Journey struct {
	Path           string
	IntentText     string
	Context        map[string]any
	Legs           []Leg
	Status         string
	NextStep       *int
	ParkedAt       string
	Awaiting       string
	EscalationNote string
	EventsConsumed []string
}

// NewJourney builds a journey backed by the given markdown record path.
func NewJourney(path string) *Journey {
	return &Journey{Path: path, Status: journeyInProgress, Context: map[string]any{}}
}

// Decision is the last leg's decision, or "".
func (j *Journey) Decision() string {
	if len(j.Legs) == 0 {
		return ""
	}
	return j.Legs[len(j.Legs)-1].Decision
}

type authoredStep struct {
	Workflow *Workflow
	Step     *Step
}

// retriesExhaustedError marks a leg that failed past its declared retry budget;
// the journey surfaces it as status FAILED, never as an exception.
type retriesExhaustedError struct{ msg string }

func (e *retriesExhaustedError) Error() string { return e.msg }

// Run walks the remaining legs. On the first run an intent is required; a resumed
// journey reads its own record. It returns the journey's status (governed
// outcomes are a status, not an error); a genuine uncaught fault propagates so
// the record resumes where it ends.
func (j *Journey) Run(rt *Runtime, intent *Intent, approval *ApprovalVerdict) (string, error) {
	authored, err := authoredSteps(rt)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(j.Path); statErr == nil {
		if err := j.load(); err != nil {
			return "", err
		}
		if err := j.verifyRecordMatches(authored); err != nil {
			return "", err
		}
	} else if intent != nil {
		j.IntentText, j.Context = intent.Text, copyContext(intent.Context)
		if err := j.save(); err != nil {
			return "", err
		}
	} else {
		return "", fmt.Errorf("journey %q has no record yet -- the first run needs an intent", j.Path)
	}

	switch j.Status {
	case journeyCompleted, journeyBlocked, journeyFailed:
		return j.Status, nil
	case journeyPending, journeyEscalated:
		if approval == nil {
			return j.Status, nil
		}
	}

	if err := j.consumeEvents(rt); err != nil {
		return "", err
	}

	// A parked leg is retried with the human's verdict; decided legs are settled.
	decided := j.Legs[:0:0]
	for _, leg := range j.Legs {
		if leg.Status == "decided" {
			decided = append(decided, leg)
		}
	}
	j.Legs = decided
	walked := map[int]int{}
	for _, leg := range j.Legs {
		walked[leg.Step]++
	}
	position := 0
	switch {
	case j.NextStep != nil:
		position = *j.NextStep
	case len(j.Legs) > 0:
		position = j.Legs[len(j.Legs)-1].Step + 1
	default:
		position = 1
	}

	for position >= 1 && position <= len(authored) {
		workflow, step := authored[position-1].Workflow, authored[position-1].Step
		leg := Leg{Number: len(j.Legs) + 1, Workflow: workflow.Name, Instruction: step.Instruction, Step: position, Status: journeyInProgress}
		legApproval := approval
		approval = nil // the verdict applies to one leg only

		decision, walkErr := j.walkLeg(rt, step, legApproval, workflow, leg)
		if walkErr != nil {
			var park *ApprovalRequiredError
			var exhausted *retriesExhaustedError
			switch {
			case errors.As(walkErr, &park):
				leg.Decision, leg.Status = walkErr.Error(), journeyPending
				j.Legs = append(j.Legs, leg)
				j.Status = journeyPending
				j.ParkedAt = time.Now().UTC().Format(parkedTimeFormat)
				j.Awaiting = strings.Join(policyNames(park.Policies), ", ")
				j.save()
				return j.Status, nil
			case errors.As(walkErr, &exhausted):
				leg.Decision, leg.Status = walkErr.Error(), journeyFailed
				j.Legs = append(j.Legs, leg)
				j.Status = journeyFailed
				j.save()
				return j.Status, nil
			case isBlockingError(walkErr):
				leg.Decision, leg.Status = walkErr.Error(), journeyBlocked
				j.Legs = append(j.Legs, leg)
				j.Status = journeyBlocked
				j.save()
				return j.Status, nil
			default:
				// An uncaught fault with no retry budget: propagate, so the
				// record resumes where it ends (crash-and-resume).
				return "", walkErr
			}
		}
		leg.Decision, leg.Status = decision, "decided"
		j.Legs = append(j.Legs, leg)
		walked[position]++
		j.Status = journeyInProgress
		next := j.route(rt, workflow, authored, leg, walked)
		j.NextStep = next
		if err := j.save(); err != nil {
			return "", err
		}
		if next == nil {
			break
		}
		position = *next
	}
	j.Status = journeyCompleted
	j.NextStep = nil
	if err := j.save(); err != nil {
		return "", err
	}
	return j.Status, nil
}

// -- walking -----------------------------------------------------------------

// walkLeg runs one leg's governed cycle, retried within the declared budget when
// the cycle raises a fault. Governance outcomes (blocks, approval parks) are
// never retried -- they are decisions; and with no budget declared, a fault
// propagates exactly as before, so crash-and-resume semantics stay intact.
func (j *Journey) walkLeg(rt *Runtime, step *Step, legApproval *ApprovalVerdict, workflow *Workflow, leg Leg) (string, error) {
	budget := 0
	if workflow.RetryBudget != nil {
		budget = *workflow.RetryBudget
	}
	attempts := 1 + budget
	for attempt := 1; attempt <= attempts; attempt++ {
		decision, err := rt.Reason(context.Background(), j.legIntent(step), legApproval)
		if err == nil {
			return fmt.Sprint(decision), nil
		}
		// Governance outcomes propagate immediately -- never retried.
		var park *ApprovalRequiredError
		if errors.As(err, &park) || isBlockingError(err) {
			return "", err
		}
		if budget == 0 {
			return "", err // no budget: crash-and-resume
		}
		exhausted := attempt == attempts
		output := fmt.Sprintf("leg failed (attempt %d of %d) -- retrying", attempt, attempts)
		if exhausted {
			output = fmt.Sprintf("retry budget exhausted after %d attempts -- journey FAILED", attempts)
		}
		j.record(rt, Record{
			Stage: "retry",
			Inputs: map[string]any{
				"journey": filepath.Base(j.Path), "step": fmt.Sprintf("%d: %s", leg.Step, leg.Instruction),
				"attempt": attempt, "budget": budget, "error": err.Error(),
			},
			Output:    output,
			Rationale: fmt.Sprintf("the workflow declares %d retr%s for a failed leg", budget, plural(budget)),
		})
		if exhausted {
			return "", &retriesExhaustedError{msg: fmt.Sprintf("leg failed %d times, retry budget exhausted: %v", attempts, err)}
		}
	}
	return "", &retriesExhaustedError{msg: "unreachable"}
}

// route decides where the walk goes after a decided leg. Without authored routes:
// the next step in order (mechanics, no record). With routes: the model judges
// among the authored steps, and code enforces that only authored,
// budget-respecting steps are walked. Every judged choice is a routing record.
func (j *Journey) route(rt *Runtime, workflow *Workflow, authored []authoredStep, leg Leg, walked map[int]int) *int {
	var def *int
	if leg.Step < len(authored) {
		next := leg.Step + 1
		def = &next
	}
	if workflow.Routes == "" {
		return def
	}
	inputs := map[string]any{
		"journey": filepath.Base(j.Path), "routes": workflow.Routes,
		"completed_step": fmt.Sprintf("%d: %s", leg.Step, leg.Instruction), "outcome": leg.Decision,
	}
	if rt.LM == nil {
		j.record(rt, Record{Stage: "routing", Inputs: inputs, Output: describePosition(def),
			Rationale: "no model bound -- the authored routes were not judged; continuing in order"})
		return def
	}

	var numbered []string
	for i, a := range authored {
		numbered = append(numbered, fmt.Sprintf("%d: %s", i+1, a.Step.Instruction))
	}
	out, err := RouteAfterLeg.Run(context.Background(), rt.LM, RouteAfterLegIn{
		Routes: workflow.Routes, CompletedStep: fmt.Sprintf("%d: %s", leg.Step, leg.Instruction),
		Outcome: leg.Decision, Steps: strings.Join(numbered, "\n"),
	})
	if err != nil {
		j.record(rt, Record{Stage: "routing", Inputs: inputs, Output: describePosition(def),
			Rationale: "routing could not be judged (" + err.Error() + "); continuing in order", Model: "llm"})
		return def
	}
	choice := Normalize(out.NextStep)
	rationale := out.Rationale
	var chosen *int
	switch {
	case journeyConcludeWords[choice]:
		chosen = nil
	case journeyContinueWords[choice]:
		chosen = def
	default:
		number := firstNumber(choice)
		switch {
		case number < 1 || number > len(authored):
			rationale = fmt.Sprintf("'%s' names no authored step -- continuing in order; %s", out.NextStep, rationale)
			chosen = def
		case walked[number] >= revisitBudget:
			rationale = fmt.Sprintf("step %d has already been walked %d times -- the revisit budget (%d) refuses the loop; continuing in order; %s",
				number, walked[number], revisitBudget, rationale)
			chosen = def
		default:
			n := number
			chosen = &n
		}
	}
	j.record(rt, Record{Stage: "routing", Inputs: inputs, Output: describePosition(chosen), Rationale: rationale, Model: "llm"})
	return chosen
}

func describePosition(position *int) string {
	if position == nil {
		return "conclude the journey"
	}
	return fmt.Sprintf("walk step %d next", *position)
}

// consumeEvents folds pending event documents into the journey's context --
// external signals as markdown, each consumed exactly once.
func (j *Journey) consumeEvents(rt *Runtime) error {
	eventsDir := filepath.Join(filepath.Dir(j.Path), "events")
	info, err := os.Stat(eventsDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	stem := journeyStem(j.Path)
	paths, _ := filepath.Glob(filepath.Join(eventsDir, "*.md"))
	sortStrings(paths)
	consumedAny := false
	for _, eventPath := range paths {
		eventStem := journeyStem(eventPath)
		if !(eventStem == stem || strings.HasPrefix(eventStem, stem+"-")) {
			continue
		}
		name := filepath.Base(eventPath)
		if containsStr(j.EventsConsumed, name) {
			continue
		}
		data, err := os.ReadFile(eventPath)
		if err != nil {
			return err
		}
		facts := IntentFromMarkdown(string(data)).Context
		for k, v := range facts {
			j.Context[k] = v
		}
		j.EventsConsumed = append(j.EventsConsumed, name)
		consumedAny = true
		j.record(rt, Record{Stage: "event",
			Inputs:    map[string]any{"journey": filepath.Base(j.Path), "event": name, "facts": facts},
			Output:    fmt.Sprintf("consumed %d fact(s) into the journey context", len(facts)),
			Rationale: "an external signal arrived as a markdown event document"})
	}
	if consumedAny {
		return j.save()
	}
	return nil
}

func (j *Journey) record(rt *Runtime, r Record) {
	if rt != nil && rt.ReasoningLog != nil {
		rt.ReasoningLog.Record(r)
	}
}

func authoredSteps(rt *Runtime) ([]authoredStep, error) {
	var steps []authoredStep
	for _, process := range rt.Processes {
		for _, workflow := range process.Workflows {
			for _, step := range workflow.Steps {
				steps = append(steps, authoredStep{Workflow: workflow, Step: step})
			}
		}
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("runtime %q has no workflow steps for a journey to walk", rt.Name)
	}
	return steps, nil
}

func (j *Journey) legIntent(step *Step) Intent {
	text := step.Instruction
	if j.IntentText != "" {
		text += "\n\nThe overall intent this step serves: " + j.IntentText
	}
	var transcript []string
	for _, leg := range j.Legs {
		if leg.Status == "decided" {
			transcript = append(transcript, fmt.Sprintf("- %s -> %s", leg.Instruction, leg.Decision))
		}
	}
	if len(transcript) > 0 {
		text += "\n\nEarlier legs concluded:\n" + strings.Join(transcript, "\n")
	}
	return Intent{Text: text, Context: copyContext(j.Context)}
}

func (j *Journey) verifyRecordMatches(authored []authoredStep) error {
	for _, leg := range j.Legs {
		if leg.Step > len(authored) {
			return fmt.Errorf("journey %q walked authored step %d but the stack now authors only %d steps -- the record and the stack no longer match", j.Path, leg.Step, len(authored))
		}
		if leg.Instruction != authored[leg.Step-1].Step.Instruction {
			return fmt.Errorf("journey %q leg %d walked %q but the stack now authors %q there -- resuming over a changed plan would forge the record; start a new journey instead",
				j.Path, leg.Number, leg.Instruction, authored[leg.Step-1].Step.Instruction)
		}
	}
	return nil
}

// -- the markdown record -----------------------------------------------------

func (j *Journey) save() error {
	title, _, _ := strings.Cut(j.IntentText, "\n")
	lines := []string{
		"# Journey -- " + strings.TrimSpace(title), "",
		"Status: " + j.Status,
		fmt.Sprintf("Legs walked: %d", len(j.Legs)),
	}
	if j.NextStep != nil {
		lines = append(lines, fmt.Sprintf("Next step: %d", *j.NextStep))
	}
	if j.ParkedAt != "" {
		lines = append(lines, "Parked: "+j.ParkedAt)
	}
	if j.Awaiting != "" {
		lines = append(lines, "Awaiting: "+j.Awaiting)
	}
	lines = append(lines, "", "## Intent", "", Quote(j.IntentText))
	if len(j.Context) > 0 {
		lines = append(lines, "", "Context:", "")
		for _, key := range sortedContextKeys(j.Context) {
			lines = append(lines, fmt.Sprintf("- %s: %v", key, j.Context[key]))
		}
	}
	if len(j.EventsConsumed) > 0 {
		lines = append(lines, "", "## Events", "")
		for _, name := range j.EventsConsumed {
			lines = append(lines, "- "+name)
		}
	}
	for _, leg := range j.Legs {
		lines = append(lines,
			"", fmt.Sprintf("## Leg %d -- %s (%s)", leg.Number, leg.Workflow, leg.Status), "",
			fmt.Sprintf("Step: %d", leg.Step), "Instruction: "+leg.Instruction, "",
			"Decision:", Quote(leg.Decision))
	}
	if j.EscalationNote != "" {
		lines = append(lines, "", "## Escalation", "", Quote(j.EscalationNote))
	}
	if err := os.MkdirAll(filepath.Dir(j.Path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(j.Path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func (j *Journey) load() error {
	data, err := os.ReadFile(j.Path)
	if err != nil {
		return err
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	header := (Section{Name: "journey", Lines: strings.Split(text, "\n")}).StructuredBody("status", "next step", "parked", "awaiting")
	j.Status = orDefault(header.Field("status"), journeyInProgress)
	if n := firstNumber(header.Field("next step")); n > 0 {
		j.NextStep = &n
	} else {
		j.NextStep = nil
	}
	j.ParkedAt = header.Field("parked")
	j.Awaiting = header.Field("awaiting")

	j.Legs = nil
	j.EventsConsumed = nil
	j.EscalationNote = ""
	j.Context = map[string]any{}
	for _, section := range ParseDocument(text).Sections {
		key := Normalize(section.Name)
		switch {
		case key == "intent":
			j.IntentText = Unquote(section.Lines)
			for _, bullet := range section.StructuredBody().Bullets {
				name, value, ok := strings.Cut(bullet, ": ")
				if !ok {
					name, value, ok = strings.Cut(bullet, ":")
				}
				if ok {
					j.Context[strings.TrimSpace(name)] = Coerce(value)
				}
			}
		case key == "events":
			j.EventsConsumed = append([]string{}, section.StructuredBody().Bullets...)
		case key == "escalation":
			j.EscalationNote = Unquote(section.Lines)
		case strings.HasPrefix(key, "leg"):
			j.Legs = append(j.Legs, legFromSection(section))
		}
	}
	return nil
}

func legFromSection(section Section) Leg {
	// "Leg 3 -- Underwriting Workflow (decided)"
	head, status, _ := lastCut(section.Name, " (")
	numberPart, workflow, _ := strings.Cut(head, " -- ")
	body := section.StructuredBody("instruction", "step")
	return Leg{
		Number:      firstNumber(numberPart),
		Workflow:    strings.TrimSpace(workflow),
		Instruction: body.Field("instruction"),
		Decision:    labelledBlocks(section.Lines)["decision"],
		Status:      orDefault(strings.TrimSpace(strings.TrimRight(status, ")")), journeyInProgress),
		Step:        firstNumber(body.Field("step")),
	}
}

// -- the runner --------------------------------------------------------------

// Journeys is the journey runner: one pass over every journey record in a
// directory -- resume the resumable, release the approved, escalate the expired.
// No daemon: the runner is one call, and *when* it runs is the operator's cron.
type Journeys struct{}

// RunAll makes one pass over every journey record in directory, returning each
// record's resulting status by filename. now, when non-zero, is the moment
// escalation deadlines are measured against.
func (r Journeys) RunAll(rt *Runtime, directory string, now time.Time) (map[string]string, error) {
	paths, err := filepath.Glob(filepath.Join(directory, "*.md"))
	if err != nil {
		return nil, err
	}
	sortStrings(paths)
	outcomes := map[string]string{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(strings.TrimLeft(string(data), " \t\r\n"), "# Journey") {
			continue
		}
		journey := NewJourney(path)
		if err := journey.load(); err != nil {
			return nil, err
		}
		name := filepath.Base(path)
		switch journey.Status {
		case journeyCompleted, journeyBlocked, journeyFailed:
			outcomes[name] = journey.Status
		case journeyPending, journeyEscalated:
			status, err := r.releaseOrEscalate(rt, journey, directory, now)
			if err != nil {
				return nil, err
			}
			outcomes[name] = status
		default:
			status, err := NewJourney(path).Run(rt, nil, nil)
			if err != nil {
				return nil, err
			}
			outcomes[name] = status
		}
	}
	rt.applyRetention()
	return outcomes, nil
}

func (r Journeys) releaseOrEscalate(rt *Runtime, journey *Journey, directory string, now time.Time) (string, error) {
	approval := r.approvalFor(rt, journey, directory)
	if approval != nil {
		return NewJourney(journey.Path).Run(rt, nil, approval)
	}
	return r.maybeEscalate(rt, journey, now), nil
}

// approvalFor reads the human verdict for a parked journey from
// approvals/<journey-stem>.md. An unreadable verdict is refused loudly on the
// record -- the journey stays parked, never guessed through the gate.
func (r Journeys) approvalFor(rt *Runtime, journey *Journey, directory string) *ApprovalVerdict {
	path := filepath.Join(directory, "approvals", journeyStem(journey.Path)+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	approval := parseApprovalMarkdown(string(data))
	if approval == nil || approval.Verdict == nil {
		journey.record(rt, Record{Stage: "approval",
			Inputs:    map[string]any{"journey": filepath.Base(journey.Path), "approval": path},
			Output:    fmt.Sprintf("unreadable verdict in %s -- the journey stays parked", filepath.Base(path)),
			Rationale: "a verdict outside the vocabulary is excluded, never guessed"})
		return nil
	}
	return approval
}

// maybeEscalate holds the awaited policies' declared escalation deadline against
// a parked journey. Past the deadline it is marked ESCALATED with the reason in
// its record -- still releasable by an approval, but no longer quietly waiting.
func (r Journeys) maybeEscalate(rt *Runtime, journey *Journey, now time.Time) string {
	if journey.Status == journeyEscalated {
		return journeyEscalated
	}
	policy := earliestEscalatingPolicy(rt, journey.Awaiting)
	if policy == nil || journey.ParkedAt == "" {
		return journey.Status
	}
	parked, err := time.Parse(parkedTimeFormat, journey.ParkedAt)
	if err != nil {
		return journey.Status
	}
	moment := now
	if moment.IsZero() {
		moment = time.Now()
	}
	deadline := parked.Add(time.Duration(*policy.EscalationDays * float64(24*time.Hour)))
	if moment.Before(deadline) {
		return journey.Status
	}
	journey.Status = journeyEscalated
	journey.EscalationNote = fmt.Sprintf("Parked since %s awaiting %s; policy '%s' declares escalation '%s' and the deadline has passed.",
		journey.ParkedAt, journey.Awaiting, policy.Name, policy.Escalation)
	journey.save()
	journey.record(rt, Record{Stage: "escalation",
		Inputs:    map[string]any{"journey": filepath.Base(journey.Path), "parked": journey.ParkedAt, "awaiting": journey.Awaiting, "declared": policy.Escalation},
		Output:    "journey ESCALATED -- " + journey.EscalationNote,
		Rationale: "the policy's declared escalation period passed with no approval"})
	return journeyEscalated
}

// earliestEscalatingPolicy is the awaited policy whose declared escalation period
// is shortest, or nil when none declares one.
func earliestEscalatingPolicy(rt *Runtime, awaiting string) *Policy {
	names := map[string]bool{}
	for _, name := range strings.Split(awaiting, ",") {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			names[Normalize(trimmed)] = true
		}
	}
	if len(names) == 0 {
		return nil
	}
	candidates := append([]*Policy{}, rt.Policies...)
	for _, process := range rt.Processes {
		for _, workflow := range process.Workflows {
			candidates = append(candidates, workflow.Policies...)
		}
	}
	var best *Policy
	for _, policy := range candidates {
		if !names[Normalize(policy.Name)] || policy.EscalationDays == nil {
			continue
		}
		if best == nil || *policy.EscalationDays < *best.EscalationDays {
			best = policy
		}
	}
	return best
}

// parseApprovalMarkdown reads a human verdict document into an ApprovalVerdict,
// or nil when the verdict is outside the vocabulary.
func parseApprovalMarkdown(text string) *ApprovalVerdict {
	body := (Section{Name: "approval", Lines: strings.Split(text, "\n")}).StructuredBody("verdict", "approver", "note")
	verdict := readVerdict(body.Field("verdict"))
	if verdict == nil {
		return nil
	}
	return &ApprovalVerdict{Verdict: verdict, Approver: body.Field("approver"), Note: body.Field("note")}
}

// -- helpers -----------------------------------------------------------------

// isBlockingError reports a governance stop that ends a journey (a hard block),
// as opposed to an approval park.
func isBlockingError(err error) bool {
	var pv *PolicyViolationError
	var tb *TenantBoundaryError
	var sd *SpawnDeniedError
	return errors.As(err, &pv) || errors.As(err, &tb) || errors.As(err, &sd)
}

func copyContext(context map[string]any) map[string]any {
	out := make(map[string]any, len(context))
	for k, v := range context {
		out[k] = v
	}
	return out
}

func sortedContextKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}

// journeyStem is a path's filename without its .md extension.
func journeyStem(path string) string {
	return strings.TrimSuffix(filepath.Base(path), ".md")
}

// containsStr reports whether values contains want.
func containsStr(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// firstNumber reads the leading run of digits anywhere in s as an int, or 0.
func firstNumber(s string) int {
	var digits strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else if digits.Len() > 0 {
			break
		}
	}
	if digits.Len() == 0 {
		return 0
	}
	n, _ := strconv.Atoi(digits.String())
	return n
}

func plural(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}
