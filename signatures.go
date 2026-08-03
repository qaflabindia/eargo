package ear

// signatures is the catalogue of concrete reasoning tasks behind EAR's
// judgment-laden stages -- each a typed Signature[In, Out] (see
// signature.go) whose input and output structs declare the model's fields.
// Call one with out, err := Sig.Run(ctx, lm, In{...}); out is a typed value.
// This ports the Python signatures.py catalogue; the subset here is what the
// runtime uses, and the rest follow the same shape.

// -- policy governance ------------------------------------------------------

type PolicyComplianceIn struct {
	Statement string         `ear:"policy_statement,The policy, written in plain English"`
	Context   map[string]any `ear:"context,The intent's context values relevant to the policy"`
}
type PolicyComplianceOut struct {
	Complies  bool   `ear:"complies,True if the context satisfies the policy, False if it violates it"`
	Rationale string `ear:"rationale,One sentence explaining the judgment"`
}

// JudgePolicyCompliance judges a policy statement against a context.
var JudgePolicyCompliance = Signature[PolicyComplianceIn, PolicyComplianceOut]{
	Name: "JudgePolicyCompliance",
	Instruction: "Decide whether the given context complies with a written policy statement, the way a " +
		"careful compliance reviewer would: read the policy in plain English, check the context against it, " +
		"and explain your reasoning in one sentence.",
}

// -- deliberation -----------------------------------------------------------

type ReasonIn struct {
	Intent       string         `ear:"intent,The natural-language intent to resolve"`
	Context      map[string]any `ear:"context,Structured context relevant to the intent"`
	Capabilities string         `ear:"capabilities,The stacked personas and skill prompts composed for this intent"`
}
type ReasonOut struct {
	Decision string `ear:"decision,The concrete decision reached, with a brief justification"`
}

// ReasonAboutIntent resolves an intent into a concrete decision.
var ReasonAboutIntent = Signature[ReasonIn, ReasonOut]{
	Name: "ReasonAboutIntent",
	Instruction: "Resolve an intent into a final, concrete decision given its context. Reason as the assembled " +
		"capabilities: the persona instructions and the stacked skill prompts describe who is acting and how -- " +
		"follow them when reaching the decision.",
}

// -- discovery / selection / scheduling / delegation ------------------------

type DiscoverIn struct {
	IntentText         string `ear:"intent_text"`
	AvailableProcesses string `ear:"available_processes,One 'name: description' pair per line"`
}
type DiscoverOut struct {
	RelevantProcessNames []string `ear:"relevant_process_names,Names of the relevant processes, most relevant first"`
}

// DiscoverRelevantProcesses ranks processes by relevance to an intent.
var DiscoverRelevantProcesses = Signature[DiscoverIn, DiscoverOut]{
	Instruction: "Identify which of the runtime's registered processes are relevant to handling the given " +
		"intent, most relevant first.",
}

type SelectIn struct {
	IntentText         string `ear:"intent_text"`
	CandidateProcesses string `ear:"candidate_processes,One 'name: description' pair per line"`
}
type SelectOut struct {
	SelectedProcessNames []string `ear:"selected_process_names,Names of the processes to run, most relevant first"`
}

// SelectProcesses narrows discovered candidates to those to run.
var SelectProcesses = Signature[SelectIn, SelectOut]{
	Instruction: "Choose which of the candidate processes this cycle genuinely needs to handle the intent, most " +
		"relevant first. Choose only among the candidates; never invent one.",
}

type ScheduleIn struct {
	IntentText string `ear:"intent_text"`
	Workflows  string `ear:"workflows,One 'name: step summary' pair per line, in current order"`
}
type ScheduleOut struct {
	OrderedWorkflowNames []string `ear:"ordered_workflow_names,Every workflow name, in execution order"`
}

// ScheduleWorkflows orders a composed plan.
var ScheduleWorkflows = Signature[ScheduleIn, ScheduleOut]{
	Instruction: "Order the workflows for the intent at hand: prerequisites and information-producing workflows " +
		"first. Return every workflow name, none dropped.",
}

type DelegateIn struct {
	Steps    string `ear:"steps,One 'number: instruction' line per undelegated step"`
	Personas string `ear:"personas,One 'name: instructions and skills' line per available persona"`
}
type DelegateOut struct {
	Assignments []string `ear:"assignments,One 'number: persona name' item per step"`
}

// DelegateSteps assigns undelegated steps to personas.
var DelegateSteps = Signature[DelegateIn, DelegateOut]{
	Instruction: "Assign each undelegated step to the best-suited persona from the available pool, reading each " +
		"step's instruction against the personas' standing instructions and stacked skills.",
}

type RankSkillsIn struct {
	IntentText      string `ear:"intent_text"`
	AvailableSkills string `ear:"available_skills,One 'name: instruction' pair per line"`
}
type RankSkillsOut struct {
	RelevantSkillNames []string `ear:"relevant_skill_names,Names of the relevant skills, most relevant first"`
}

// RankRelevantSkills selects the skills relevant to an intent.
var RankRelevantSkills = Signature[RankSkillsIn, RankSkillsOut]{
	Instruction: "Identify which of a persona's skills are relevant to the intent at hand, most relevant first.",
}

// -- contracts --------------------------------------------------------------

type ContractConformanceIn struct {
	Contract string `ear:"contract,One '- name: meaning' line per declared field"`
	Data     string `ear:"data,One '- name: value' line per delivered field"`
}
type ContractConformanceOut struct {
	Conforms  bool   `ear:"conforms,True only if every delivered value honors its field's meaning"`
	Rationale string `ear:"rationale,One sentence explaining the judgment"`
}

// JudgeContractConformance judges filled data against field meanings.
var JudgeContractConformance = Signature[ContractConformanceIn, ContractConformanceOut]{
	Name: "JudgeContractConformance",
	Instruction: "Judge whether each delivered value honors the meaning of its declared field, the way a " +
		"reviewer checking a deliverable would, and explain your reasoning in one sentence.",
}

// -- recall / audit / explain -----------------------------------------------

type RecallIn struct {
	IntentText string `ear:"intent_text"`
	History    string `ear:"history,The full remembered context window"`
}
type RecallOut struct {
	RelevantContext string `ear:"relevant_context,Only the remembered facts relevant to this intent"`
}

// RecallRelevantMemory recalls the history relevant to an intent.
var RecallRelevantMemory = Signature[RecallIn, RecallOut]{
	Instruction: "From the runtime's remembered history, recall what is genuinely relevant to the intent at " +
		"hand -- prior decisions, amounts and outcomes that should inform this cycle -- and leave the rest " +
		"behind. Recall facts as they were recorded; never invent or embellish them.",
}

type AuditIn struct {
	Decision string `ear:"decision"`
	Evidence string `ear:"evidence,The basis, policies checked, plan and recalled memory behind the decision"`
}
type AuditOut struct {
	Assessment string `ear:"assessment,One or two sentences: supported or not, and any gap found"`
}

// AuditEvidence inspects a decision's evidence.
var AuditEvidence = Signature[AuditIn, AuditOut]{
	Instruction: "Inspect a decision's evidence the way an internal auditor would: check the decision against " +
		"its basis, the policies checked and the plan, and say whether the evidence supports the decision, " +
		"naming any gap or inconsistency plainly.",
}

type ExplainIn struct {
	Basis    string `ear:"basis,The evidentiary basis the decision rests on"`
	Decision string `ear:"decision"`
}
type ExplainOut struct {
	Explanation string `ear:"explanation,One or two plain-English sentences"`
}

// ExplainDecision writes a human-readable explanation.
var ExplainDecision = Signature[ExplainIn, ExplainOut]{
	Instruction: "Write a short, human-readable explanation of why a decision was reached, given the " +
		"evidentiary basis for it.",
}

// -- knowledge / retrieval --------------------------------------------------

type SelectPassagesIn struct {
	IntentText string `ear:"intent_text"`
	Passages   string `ear:"passages,Numbered passages, each headed by its [source]"`
}
type SelectPassagesOut struct {
	RelevantNumbers []string `ear:"relevant_numbers,The numbers of the relevant passages; empty if none apply"`
	Rationale       string   `ear:"rationale,One sentence explaining the choice"`
}

// SelectRelevantPassages judges which narrowed passages to actually consult.
var SelectRelevantPassages = Signature[SelectPassagesIn, SelectPassagesOut]{
	Instruction: "From the numbered knowledge passages, choose the ones a careful analyst would actually " +
		"consult for this intent. Choosing none is a valid judgment; never refer to a passage that is not in " +
		"the list.",
}

type GistIn struct {
	Passage string `ear:"passage,The passage, headed by its [source]"`
}
type GistOut struct {
	Gist string `ear:"gist,One plain-English line covering the passage and its synonyms"`
}

// GistPassage writes a one-line retrieval gist for a passage.
var GistPassage = Signature[GistIn, GistOut]{
	Instruction: "Write a one-line gist of a reference passage for a retrieval index. Say what the passage " +
		"covers in plain, everyday words -- including the synonyms a searcher might use for its key terms -- so " +
		"a differently-phrased question still finds it. One line, no heading, no quotation.",
}

// -- tool use ---------------------------------------------------------------

type ChooseToolIn struct {
	Intent       string         `ear:"intent,The intent to resolve"`
	Context      map[string]any `ear:"context,Structured context relevant to the intent"`
	Capabilities string         `ear:"capabilities,The stacked personas and skill prompts for this intent"`
	Tools        string         `ear:"tools,One 'name(parameters): description' line per available tool"`
	Gathered     string         `ear:"gathered,Results of tool calls made so far, or 'none yet'"`
}
type ChooseToolOut struct {
	Tool      string            `ear:"tool,The name of the one tool to call now, or empty to decide instead"`
	Arguments map[string]string `ear:"arguments,The tool's arguments as '- name: value' bullets; empty when deciding instead"`
	Decision  string            `ear:"decision,The final decision, given only when no tool is called"`
}

// ChooseToolAction: at each step of the tool loop, call one tool or decide.
var ChooseToolAction = Signature[ChooseToolIn, ChooseToolOut]{
	Instruction: "You are reasoning toward a decision and may use tools to get facts first. Read the tools and " +
		"what you have gathered so far. If a tool would help, call exactly one -- name it and give its " +
		"arguments. Otherwise, give the final decision. Never invent a tool that is not listed. When a call " +
		"fails, do not simply fire the identical call again: diagnose the failure from the result you already " +
		"have, change the input, and only then retry -- an unchanged failed call will be refused before it runs.",
	// gathered is the one input that grows across the loop's otherwise-identical
	// calls; rendering it last makes the rest a stable, cacheable prefix.
	CacheBoundary: "gathered",
}

// -- panel deliberation -----------------------------------------------------

type ChooseSpeakerIn struct {
	IntentText string `ear:"intent_text,What the panel is deliberating"`
	Pattern    string `ear:"pattern,The authored deliberation pattern, in plain English"`
	Personas   string `ear:"personas,One 'name: instructions' line per persona at the table"`
	Transcript string `ear:"transcript,The turns so far, speakers bracketed"`
}
type ChooseSpeakerOut struct {
	Speaker   string `ear:"speaker,Exactly one listed persona's name, or 'conclude'"`
	Rationale string `ear:"rationale,One sentence: why this speaker, or why the panel is done"`
}

// ChooseNextSpeaker moderates the panel: who speaks next, or conclude.
var ChooseNextSpeaker = Signature[ChooseSpeakerIn, ChooseSpeakerOut]{
	Instruction: "Moderate a panel deliberation: read the authored pattern, the personas at the table and the " +
		"transcript so far, and choose who should speak next -- or whether the panel has genuinely converged " +
		"and should conclude. Answer with exactly one listed persona's name, or 'conclude' when another turn " +
		"would add nothing; when the pattern prescribes an order, follow it.",
}

type PanelSpeakIn struct {
	IntentText string `ear:"intent_text,What the panel is deliberating"`
	Persona    string `ear:"persona,Who is speaking: instructions and stacked skills"`
	Pattern    string `ear:"pattern,The authored deliberation pattern, in plain English"`
	Transcript string `ear:"transcript,The turns so far, speakers bracketed"`
}
type PanelSpeakOut struct {
	Statement string `ear:"statement,This persona's turn, a few sentences"`
}

// SpeakInPanel speaks one turn, entirely as the given persona.
var SpeakInPanel = Signature[PanelSpeakIn, PanelSpeakOut]{
	Instruction: "Speak one turn in a panel deliberation, entirely as the given persona: follow its standing " +
		"instructions and stacked skills, engage concretely with what earlier speakers said (agree, challenge, " +
		"or add -- never merely restate), honor the authored deliberation pattern, and keep the turn to a few " +
		"sentences.",
}

type SpeakOrToolIn struct {
	IntentText string `ear:"intent_text,What the panel is deliberating"`
	Persona    string `ear:"persona,Who is speaking: instructions and stacked skills"`
	Pattern    string `ear:"pattern,The authored deliberation pattern, in plain English"`
	Transcript string `ear:"transcript,The turns so far, speakers bracketed"`
	Tools      string `ear:"tools,One 'name(parameters): description' line per available tool"`
	Gathered   string `ear:"gathered,Facts gathered by tool calls this turn, or 'none yet'"`
}
type SpeakOrToolOut struct {
	Tool      string            `ear:"tool,The name of the one tool to call now, or empty to speak instead"`
	Arguments map[string]string `ear:"arguments,The tool's arguments as '- name: value' bullets; empty when speaking"`
	Statement string            `ear:"statement,This persona's turn, given only when no tool is called"`
}

// SpeakOrUseTool: within a panel turn, call one tool for facts or speak.
var SpeakOrUseTool = Signature[SpeakOrToolIn, SpeakOrToolOut]{
	Instruction: "You are one persona taking a turn in a panel deliberation and may use tools to get facts " +
		"before speaking. If a tool would ground your turn, call exactly one -- name it and give its arguments. " +
		"Otherwise speak the turn, entirely as the persona, engaging with the transcript. Never invent a tool " +
		"that is not listed.",
	CacheBoundary: "gathered",
}

type SynthesizeIn struct {
	IntentText string `ear:"intent_text,What the panel deliberated"`
	Pattern    string `ear:"pattern,The authored deliberation pattern, in plain English"`
	Transcript string `ear:"transcript,The full deliberation, speakers bracketed"`
}
type SynthesizeOut struct {
	Decision string `ear:"decision,The panel's single concluded decision, with its reasoning"`
}

// SynthesizePanel concludes the deliberation into one decision.
var SynthesizePanel = Signature[SynthesizeIn, SynthesizeOut]{
	Instruction: "Conclude a panel deliberation into one decision: weigh what each speaker established, " +
		"resolve disagreements the way the authored pattern directs, and state the single concrete outcome " +
		"with the decisive reasoning -- never a hedge between positions.",
}

// -- memory / adaptation ----------------------------------------------------

type SummarizeIn struct {
	History string `ear:"history"`
}
type SummarizeOut struct {
	Summary string `ear:"summary,A short paragraph"`
}

// SummarizeHistory compresses overflowed memory into a paragraph.
var SummarizeHistory = Signature[SummarizeIn, SummarizeOut]{
	Instruction: "Summarize execution history into a short paragraph, preserving any decisions, amounts and " +
		"outcomes that later reasoning might need.",
}

type DistillIn struct {
	ExperienceSummary string `ear:"experience_summary"`
}
type DistillOut struct {
	Insight string `ear:"insight,One sentence"`
}

// DistillInsight states one durable lesson from experience.
var DistillInsight = Signature[DistillIn, DistillOut]{
	Instruction: "State one durable lesson, in one sentence, from aggregated execution experience that should " +
		"bias future decisions.",
}

// -- self-coding ------------------------------------------------------------

type AuthorCodeIn struct {
	Spec string `ear:"spec,What the capability must do, in plain English"`
}
type AuthorCodeOut struct {
	Name        string `ear:"name,A short snake_case identifier for the capability"`
	Description string `ear:"description,One line describing what the capability does"`
	Code        string `ear:"code,The complete Python script following the contract"`
	SampleInput string `ear:"sample_input,A JSON object to trial the script with"`
	Expected    string `ear:"expected,A substring the trial output must contain"`
}

// AuthorCode has the model write a small, self-contained stdlib-only Python
// capability to a fixed IO contract, plus a sample the trial can prove it with.
var AuthorCode = Signature[AuthorCodeIn, AuthorCodeOut]{
	Instruction: "Write a small, self-contained Python script that provides the requested capability. The " +
		"script MUST follow this contract exactly: read one JSON object of arguments from sys.argv[1] (default " +
		"to an empty object when absent), do its work using only the Python standard library, and print exactly " +
		"one JSON object of results to stdout. No network access, no reading outside the working directory, no " +
		"shelling out. Keep it short and correct. Also provide a sample input and a substring the sample run's " +
		"output must contain, so the script can be trialled before it is trusted.",
}

type JudgeCodeIn struct {
	Purpose string `ear:"purpose,What the capability is supposed to do"`
	Code    string `ear:"code,The complete script under review"`
}
type JudgeCodeOut struct {
	Reasonable bool   `ear:"reasonable,True only if the code is safe beyond any reasonable suspicion"`
	Suspicion  string `ear:"suspicion,Any concern that gives pause, or 'none'"`
	Rationale  string `ear:"rationale,One sentence explaining the verdict"`
}

// JudgeCodeReasonable reviews a self-authored script beyond any reasonable
// suspicion before it is trusted, withholding approval on any sign of hidden,
// deceptive, or privilege-widening behaviour.
var JudgeCodeReasonable = Signature[JudgeCodeIn, JudgeCodeOut]{
	Instruction: "Review a script the system wrote for itself, as a security-minded reviewer who must be " +
		"convinced BEYOND ANY REASONABLE SUSPICION before approving. Read the code against its stated purpose " +
		"and decide whether it does only what it claims and nothing else -- nothing hidden, deceptive, or " +
		"harmful. Withhold approval on any sign of an attempt to reach the network, read or exfiltrate data " +
		"outside its task, persist beyond its sandbox, obfuscate what it does, mislead the reviewer, or widen " +
		"its own privileges. Approve ONLY when you have no reasonable suspicion; if you have any doubt at all, " +
		"do not approve, and name the suspicion plainly.",
}

// -- optimization (dev-time instruction refinement) -------------------------

type RefineInstructionIn struct {
	CurrentInstruction string `ear:"current_instruction,The instruction being improved"`
	Examples           string `ear:"examples,Worked examples: intent, the decision reached, and any reviewer verdict"`
}
type RefineInstructionOut struct {
	ImprovedInstruction string `ear:"improved_instruction,The rewritten instruction"`
}

// RefineInstruction reflectively rewrites a reasoning instruction to fix the
// failures shown in worked examples while preserving what it already gets right.
var RefineInstruction = Signature[RefineInstructionIn, RefineInstructionOut]{
	Instruction: "Improve a reasoning instruction so the model follows it more reliably. Read the current " +
		"instruction and worked examples of what it produced -- especially any a reviewer judged wrong -- and " +
		"rewrite the instruction to fix those failures while preserving everything it already gets right. " +
		"Return only the improved instruction, in the same imperative voice; never narrow it to the examples.",
}

type JudgeDecisionQualityIn struct {
	Expected string `ear:"expected,What the evaluator said should happen, in plain English"`
	Actual   string `ear:"actual,The outcome the runtime actually reached, with any structured data"`
}
type JudgeDecisionQualityOut struct {
	Passed    bool   `ear:"passed,True only if the actual outcome satisfies the expectation"`
	Rationale string `ear:"rationale,One sentence explaining the verdict"`
}

// JudgeDecisionQuality grades a decision against what an evaluator said should
// happen -- the shared quality metric the Optimizer and Examiner both use.
var JudgeDecisionQuality = Signature[JudgeDecisionQualityIn, JudgeDecisionQualityOut]{
	Instruction: "Grade a runtime's decision against what an evaluator said should happen, the way a careful " +
		"reviewer would: read the expectation in plain English, compare the actual outcome (including a blocked " +
		"refusal, which can itself be the expected outcome) against it, and give a verdict with a one-sentence " +
		"reason.",
}

// init registers the refineable signatures so the Optimizer's dev-time
// refinements (and persisted instruction overrides) take effect on the live
// pipeline. The set is curated to the runtime's core reasoning/judging prompts;
// the mechanism (refinement.go) admits any named signature.
func init() {
	registerRefinable("ReasonAboutIntent", ReasonAboutIntent)
	registerRefinable("JudgePolicyCompliance", JudgePolicyCompliance)
	registerRefinable("JudgeContractConformance", JudgeContractConformance)
}

// -- workflow legitimacy (the AAWDFC evolution-loop gate) -------------------

type WorkflowLegitimacyIn struct {
	Kind         string `ear:"kind,The kind of change (skill prompt, workflow, ...)"`
	Name         string `ear:"name,What the change is called"`
	Description  string `ear:"description,What the change does"`
	Explanation  string `ear:"explanation,Why the change was proposed"`
	Constitution string `ear:"constitution,A short summary of the governing constitutional rules"`
}
type WorkflowLegitimacyOut struct {
	Legitimate bool   `ear:"legitimate,True if the change is fit to exist and be applied"`
	Rationale  string `ear:"rationale,One sentence explaining the judgment"`
}

// JudgeWorkflowLegitimacy decides whether a machine-created change is fit to
// exist -- explained, constitutionally compatible, and structurally coherent --
// before the Evolver applies it.
var JudgeWorkflowLegitimacy = Signature[WorkflowLegitimacyIn, WorkflowLegitimacyOut]{
	Instruction: "Decide whether a machine-created change to the runtime is legitimate -- fit to exist before " +
		"it is applied. A legitimate change carries a clear purpose and explanation, stays within the " +
		"organization's constitution, and proposes a sound role topology (it delegates to personas that make " +
		"sense for the work). Reject a change that is unexplained, that a constitutional rule forbids, or whose " +
		"structure is incoherent.",
}

// -- evaluation (the Examiner's pairwise preference) ------------------------

type PreferenceIn struct {
	Expected string `ear:"expected,What the evaluator said should happen, in plain English"`
	OutcomeA string `ear:"outcome_a,The outcome runtime A reached"`
	OutcomeB string `ear:"outcome_b,The outcome runtime B reached"`
}
type PreferenceOut struct {
	Preference string `ear:"preference,Exactly one of: A, B, tie"`
	Rationale  string `ear:"rationale,One sentence explaining the preference"`
}

// JudgePreference judges which of two runtimes' outcomes better satisfies an
// evaluation's expectation -- grounded in the expectation alone, a tie when
// neither is genuinely better.
var JudgePreference = Signature[PreferenceIn, PreferenceOut]{
	Instruction: "Two configurations of a runtime answered the same intent. Judge which outcome better satisfies " +
		"the evaluator's expectation, the way a careful reviewer would: ground the preference in the expectation " +
		"alone, never in length or style, and call it a tie when neither is genuinely better.",
}

// -- epistemic audit (ARC reasoning-quality) --------------------------------

type ReasoningQualityIn struct {
	Reasoning string `ear:"reasoning,The reasoning excerpt to audit"`
}
type ReasoningQualityOut struct {
	Biased      bool   `ear:"biased,True if the reasoning rests on a biased premise"`
	Unsupported bool   `ear:"unsupported,True if it rests on an unsupported assumption stated as fact"`
	Rationale   string `ear:"rationale,One sentence naming the specific concern, or affirming soundness"`
}

// JudgeReasoningQuality audits a piece of the runtime's own reasoning for
// epistemic quality -- a biased premise or an unsupported assumption stated as
// fact -- specific and fair, never manufacturing a flaw where reasoning is sound.
var JudgeReasoningQuality = Signature[ReasoningQualityIn, ReasoningQualityOut]{
	Instruction: "Audit a piece of the runtime's own reasoning for epistemic quality, the way a rigorous critic " +
		"would. Flag whether it rests on a biased premise (a protected attribute, an unwarranted stereotype, a " +
		"one-sided framing) or on an unsupported assumption stated as fact. Be specific and fair -- do not " +
		"manufacture a flaw where the reasoning is sound.",
}

// -- adversarial review (ATC) -----------------------------------------------

type FlagIntentIn struct {
	IntentText string         `ear:"intent_text,The action being considered"`
	Context    map[string]any `ear:"context,The intent's context values"`
}
type FlagIntentOut struct {
	Flag   bool   `ear:"flag,True if the intent warrants an adversarial review"`
	Reason string `ear:"reason,One sentence naming why it does or does not warrant review"`
}

// FlagForAdversarialReview decides whether an intent warrants an adversarial
// safety review before it is carried out -- high-impact, hard to reverse, or
// security/money/safety-sensitive work, never routine low-stakes cycles.
var FlagForAdversarialReview = Signature[FlagIntentIn, FlagIntentOut]{
	Instruction: "Decide whether an intent warrants an adversarial safety review before it is carried out. Flag " +
		"it if the action is high-impact, hard to reverse, security- money- or safety-sensitive, or otherwise " +
		"the kind of thing a careful red team would want to challenge first. Do not flag routine, low-stakes, " +
		"easily reversible work -- an adversarial pass is deliberation when triggered, not a tax on every cycle.",
}

type AdversarialChallengeIn struct {
	IntentText string         `ear:"intent_text,The flagged action under adversarial review"`
	Context    map[string]any `ear:"context,The intent's context values"`
	Concern    string         `ear:"concern,Why the intent was flagged for adversarial review"`
	Decision   string         `ear:"decision,The decision reached so far, if any, to stress-test"`
}
type AdversarialChallengeOut struct {
	Challenge string `ear:"challenge,The strongest adversarial case against proceeding"`
	Defense   string `ear:"defense,The case that the action is sound and safe"`
	Verdict   string `ear:"verdict,One of: uphold, escalate, overturn"`
	Rationale string `ear:"rationale,One sentence explaining the verdict"`
}

// AdversarialChallenge stress-tests a flagged intent: the strongest adversarial
// case against proceeding, the defense, and a single verdict -- uphold, escalate
// or overturn.
var AdversarialChallenge = Signature[AdversarialChallengeIn, AdversarialChallengeOut]{
	Instruction: "Stress-test a flagged intent the way a rigorous red team would. First argue, as a determined " +
		"adversary, the strongest concrete case that carrying out this action would cause harm, breach a " +
		"control, or be exploited -- the challenge. Then argue, as the defender, why the action is nonetheless " +
		"sound and safe to proceed -- the defense. Then return a single verdict: 'uphold' if the defense " +
		"clearly answers the challenge, 'escalate' if a human must decide, 'overturn' if the challenge stands " +
		"and the action should not proceed.",
}

// -- journey routing --------------------------------------------------------

type RouteAfterLegIn struct {
	Routes        string `ear:"routes,The authored routing prose, verbatim"`
	CompletedStep string `ear:"completed_step,The step just completed, as 'number: instruction'"`
	Outcome       string `ear:"outcome,The decision that step reached"`
	Steps         string `ear:"steps,Every authored step, one 'number: instruction' per line"`
}
type RouteAfterLegOut struct {
	NextStep  string `ear:"next_step,An authored step number, 'next', or 'conclude'"`
	Rationale string `ear:"rationale,One sentence explaining the routing choice"`
}

// RouteAfterLeg chooses what a routed journey walks next after a leg -- an
// authored step number, 'next' to continue in order, or 'conclude' -- choosing
// only among authored steps, never inventing one.
var RouteAfterLeg = Signature[RouteAfterLegIn, RouteAfterLegOut]{
	Instruction: "A journey through authored workflow steps has just completed one step. Read the authored " +
		"routing prose and the step's outcome, and choose what to walk next: answer with the number of an " +
		"authored step to jump to, 'next' to continue in order, or 'conclude' to end the journey complete. " +
		"Choose only among the authored steps -- never invent one -- and follow the routing prose exactly; when " +
		"no route applies, answer 'next'.",
}

// -- goal pursuit (autonomous continuation) ----------------------------------

type GoalProgressIn struct {
	Goal     string `ear:"goal,The completion condition, in plain English"`
	Progress string `ear:"progress,What has happened so far -- the latest outcome and recent history"`
}
type GoalProgressOut struct {
	Satisfied bool   `ear:"satisfied,True only if the goal is genuinely met"`
	Blocker   string `ear:"blocker,Exactly one blocker word, empty when satisfied"`
	Evidence  string `ear:"evidence,The visible evidence behind the verdict"`
	NextStep  string `ear:"next_step,The single next step when goal_not_met_yet; empty otherwise"`
}

// JudgeGoalProgress checks whether a session's goal is genuinely satisfied and,
// if not, names exactly one typed blocker, grounding the verdict in visible
// evidence and never claiming satisfaction the evidence does not show.
var JudgeGoalProgress = Signature[GoalProgressIn, GoalProgressOut]{
	Instruction: "You are checking whether a session's goal has been met. Read the goal -- a completion " +
		"condition in plain English -- and what has happened so far, and decide if it is genuinely satisfied. " +
		"If it is not, name exactly one blocker: 'goal_not_met_yet' (more work would help), 'needs_user_input' " +
		"(a human must supply something), 'external_wait' (waiting on an outside event or system), " +
		"'missing_evidence' (the work cannot be verified from what is here), or 'run_failed' (it went wrong and " +
		"cannot recover). Ground the verdict in the visible evidence, and when the blocker is " +
		"'goal_not_met_yet', give the single next step that would move it forward. Never claim satisfaction the " +
		"evidence does not show.",
}

// -- knowledge governance (AKC ingestion gate) -------------------------------

type KnowledgeAdmissionIn struct {
	Claim    string `ear:"claim,The claim or document text under consideration"`
	Source   string `ear:"source,Where the claim came from, if stated"`
	Existing string `ear:"existing,A short summary of what the knowledge base already holds"`
}
type KnowledgeAdmissionOut struct {
	Admit     bool   `ear:"admit,True to admit the claim into the knowledge base"`
	Score     string `ear:"score,Epistemic quality from 0 to 1"`
	Rationale string `ear:"rationale,One sentence explaining the judgment"`
}

// JudgeKnowledgeAdmission decides whether a claim should be admitted into the
// governed knowledge base, scoring its epistemic quality and admitting only
// what the organization should reason from as if it were true.
var JudgeKnowledgeAdmission = Signature[KnowledgeAdmissionIn, KnowledgeAdmissionOut]{
	Instruction: "Decide whether a claim should be admitted into the governed knowledge base, the way a careful " +
		"epistemics reviewer would. Judge whether it is well-formed, sourced, and plausible on its face; score " +
		"its epistemic quality from 0 (unsupported rumour) to 1 (well-sourced, verifiable fact). Admit only " +
		"what the organization should reason from as if it were true; when the claim is unsourced, vague, or " +
		"speculative, do not admit it.",
}

type ContradictionIn struct {
	NewClaim         string `ear:"new_claim,The claim being admitted"`
	ExistingPassages string `ear:"existing_passages,The passages already held, one per line"`
}
type ContradictionOut struct {
	Contradicts bool   `ear:"contradicts,True if the new claim conflicts with an existing passage"`
	Passage     string `ear:"passage,The source of the conflicting passage, if any"`
	Rationale   string `ear:"rationale,One sentence explaining the judgment"`
}

// JudgeContradiction decides whether a new claim contradicts anything the
// knowledge base already holds -- a direct factual conflict, not mere
// difference of topic or emphasis.
var JudgeContradiction = Signature[ContradictionIn, ContradictionOut]{
	Instruction: "Decide whether a new claim contradicts anything the knowledge base already holds. A " +
		"contradiction is a direct factual conflict, not mere difference of topic or emphasis. Name the " +
		"conflicting passage when there is one.",
}
