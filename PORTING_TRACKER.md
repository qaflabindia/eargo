# EAR → Go porting tracker

Living status of the Go port (`go/`) against the Python package (`ear/`, ~88
modules, ~21.5k lines). Update the marks as work lands.

**Legend**

| Mark | Meaning |
| --- | --- |
| ✅ | Done — behaviour-complete for the ported scope, tested |
| 🟡 | Partial — deterministic path done; an LLM path or sub-feature pending |
| 🟣 | Ported-but-dormant — engine/signature exists, not wired into the cycle |
| 🔵 | Reconceived — intentionally different design from Python (not a gap) |
| ⬜ | Not started |

**Progress summary**

| Area | ✅ | 🟡 | 🟣 | 🔵 | ⬜ |
| --- | --- | --- | --- | --- | --- |
| Core data model & spine | 17 | 0 | 0 | 0 | 0 |
| Pipeline stages | 15 | 0 | 0 | 0 | 0 |
| DSPy layer (engine/LM) | 5 | 1 | 0 | 0 | 0 |
| Strategy / loader | 2 | 1 | 0 | 0 | 0 |
| Go-idiom enhancements | 8 | 0 | 0 | 0 | 0 |
| Category B (infra/AGI planes) | 31 | 0 | 0 | 1 | 12 |

---

## 1. Core data model & spine

- ✅ `intent` — Intent, markdown round-trip
- ✅ `skill` — Skill, instruction fallback, markdown
- ✅ `persona` — Persona, skill stacking
- ✅ `step` — Step, delegation
- ✅ `workflow` — steps/policies/contract/RetryBudget ✅; **`Pattern:` wired** (convenes a `Panel` when the scheduled plan carries a pattern and ≥2 personas); **`Routes:` wired** (judged after each leg by `Journey`'s `RouteAfterLeg`, revisit budget enforced in code)
- ✅ `process` — Process, workflow stacking
- ✅ `tool` — Tool data model + describe
- ✅ `contract` — structural `Judge` + `_formalize` skip (no model) ✅; **LLM field extraction + `JudgeContractConformance` + hinted retry wired** (`contract.go`, formalize stage)
- ✅ `policy` — fallback-expr + LLM judge + approval gates + approvers + escalation-days
- ✅ `tenant` — Tenant, fiscal-year bounds
- ✅ `section` — parser, Coerce/Normalize/Quote, `argumentBlocks`
- ✅ `safe_evaluator` — `safeeval.go`, tokenizer + recursive-descent, no eval
- ✅ `evidence` — Evidence
- ✅ `memory` — layers + context window ✅; **LLM summarizer wired** via `Memory.Summarizer` (`SummarizeHistory`, digest fallback)
- ✅ `experience` — Experience aggregation
- ✅ `adaptation` — deterministic most-common ✅; **LLM distill wired** via `AdaptationBank.Distiller` (`DistillInsight`, most-common fallback)
- ✅ `adapter` — as `Runtime.adapt` + `AdaptEvery`
- ✅ `reasoning_log` — records + JSONL sink + iterator + retention + token accounting + **dollar costing + usage-report ledger + hash-chain/verify** + **persisted `TrailFile`** (md/JSONL codec by extension, cycle numbering + chain resumed across sessions, `VerifyTrail` names the exact tampered record, `ReadTrail` lossless JSONL read-back) ✅

## 2. Pipeline stages

A **composable `[]Stage` pipeline** over a shared `*Cycle` (see `cycle.go`,
`stages.go`) — reorderable/insertable/removable, not a hardcoded straight
line. Each judged stage branches deterministic-or-LLM on `Runtime.LM`, so
binding a model lights up the ported signatures with no pipeline change.

- ✅ `governor` — concurrent, seam-judged (`PolicyJudge`), fail-closed
- ✅ `discoverer` — keyword ✅ + `DiscoverRelevantProcesses` wired
- ✅ `selector` — dedupe ✅ + `SelectProcesses` wired (>1 candidate)
- ✅ `composer` — flatten
- ✅ `scheduler` — composition order ✅ + `ScheduleWorkflows` wired (>1 workflow)
- ✅ `delegator` — authored-only ✅ + `DelegateSteps` wired
- ✅ `deliberator`/`decider`/`executor`/`performer`/`orchestrator`/`initializer` — collapsed into the pipeline
- ✅ `recaller` — full-window ✅ + `RecallRelevantMemory` wired
- ✅ `explainer` — f-string ✅ + `ExplainDecision` wired
- ✅ `auditor` — audited flag ✅ + `AuditEvidence` wired
- ✅ `learner` — observe into Experience
- ✅ `validator` — empty-decision guard
- ✅ `reasoner` — deterministic + `LMReasoner`/`ReasonAboutIntent` + progressive skill selection + **native tool-use loop** (`ChooseToolAction`, recovery discipline) ✅
- ✅ `librarian` — BM25 retrieval + **LLM relevance judging** (`SelectRelevantPassages`) + RAG augmentation + citations, all wired

## 3. DSPy layer (EAR's native structured prompting)

- ✅ `judgment` — `judgment.go`: Field/Kind/Judgment, render, parse, Prediction, cache boundary
- ✅ `signatures` — typed `Signature[In,Out]` catalogue, all wired (13 core + ChooseToolAction/SelectRelevantPassages/GistPassage + the four panel signatures: ChooseNextSpeaker/SpeakInPanel/SpeakOrUseTool/SynthesizePanel)
  (policy, reason, discover, select, schedule, delegate, recall, explain,
  audit, contract-conformance, summarize, distill, rank-skills); ~20 more
  Python signatures not yet ported
- ✅ `llm` — `lm.go`+`llm_client.go`: LM interface, ScriptedLM, HTTPClient (Anthropic + OpenAI-compatible), retries, cache-prefix, usage/`CallHistory`
- ✅ `skill_selector` — `RankRelevantSkills` wired: progressive per-persona skill selection in the LM reasoner (>1-skill guard, all-skills fallback)
- ✅ `model_binding` — reconceived as `Reasoner`/`PolicyJudge` seams + `Runtime.LM`; **memory.md `## Model Selection` auto-binds at load** (provider/model/params from prose, key from the named env var, deterministic fallback when absent); `WithLM` the programmatic path

**Seam wiring status:** all 13 ported signatures are wired — the composable `[]Stage` pipeline (govern, discover, select, schedule, delegate, recall, reason, explain, audit), contract extraction/conformance, memory summarise, adaptation distil, and progressive skill selection all run against the model when one is bound.

## 4. Strategy / loader

- 🟡 `strategy` — history capacity, audit retention, tools, ontology, discovery guidance ✅; **`## MCP` wired** (declared servers parsed; `ConnectMCP` refuses any name the stack did not declare); **audit path wired** (`## Reasoning Audit Trail` → persisted `TrailFile` at load); **model binding wired** (`## Model Selection` auto-binds at load, key from env); **auxiliary model wired** (`## Auxiliary Model` backs memory compression + adaptation distillation, same parse rule, own fields/env var); **cross-session store wired** (`## Cross-Session Data` path parsed, restore-before/save-after); **subagent spawning wired** (`## Subagent Spawning` enable/limit → `Spawner`); sandbox / energy / evolution / toolsets ⬜ (recognised, inert — deployment-only for a library target)
- ✅ `ontology` — as part of Strategy
- ✅ `loader` — skills/personas/policies/workflows/contracts/processes/tenant/scopes + escalation + retries + strategy wiring

## 5. Go-idiom enhancements (net-new, no Python equivalent)

- ✅ `context.Context` threaded through the cycle (cancellation/deadlines)
- ✅ Concurrent governance (`parallelMap`, order-preserving, bounded)
- ✅ Functional options (`WithReasoner`/`WithPolicyJudge`/`WithLM`/`WithMemoryCapacity`/…)
- ✅ Generics (`resolve[T]`; `Catalogue[T]` collapses the store's five
  kind-specific classes into one type, with per-kind parsing supplied at
  construction)
- ✅ JSONL sink + range-over-func record iterator
- ✅ ScriptedLM deterministic test double (LLM path runs in CI, no network)
- ✅ **Budget alerts** (net-new, not in Python) — non-blocking progressive dollar-threshold alerts; **cap + thresholds authored in `memory.md` `

## 6. Category B — whole modules not started

**Accounting/reporting:** ✅ dollar costing (tokens × pricing) · ✅ usage report ledger

**Servers / UI / observability:** ✅ `server` (HTTP control plane over the Kernel: bearer auth in constant time, stacks-root confinement, deployment-supplied claim, capped bodies, pure `Handle` routing, `ear serve`) ✅ `monitor` (one shared health model distilled from the trail; fleet view worst-first, terminal frame, `ear monitor`, `GET /fleet`) ✅ `dashboard` (the same health model surfaced as `GET /fleet` JSON; a browser view is a rendering task on top, not a new source of truth) ⬜ `web` ⬜ `mail`

**Distributed / infra / persistence:** ✅ `kernel` (process table + run queue + idle loop, fleet parallelism at one cycle per instance, dispatcher seam, `## Scheduled Work` authored in memory.md, `ear kernel` daemon) ⬜ `k8s` ✅ `sandbox` (per-instance filesystem-confined workspace + governed command runner, stdlib-only: path confinement via `filepath.Rel`/`EvalSymlinks`, secret-stripped env allowlist, wall-clock timeout enforced by killing the process group (build-tagged unix/other), output cap, shell-syntax guard, `AsTools`/`AttachSandbox`, live `Capabilities`; the Python `preexec_fn` CPU/memory rlimits are intentionally not carried over — no stdlib per-child hook) ✅ `store` (db-agnostic catalogue behind a `CatalogueBackend` interface, one generic `Catalogue[T]` for all five kinds; `NewLibrary(backends)` is backend-agnostic, with a file `Store` and a `SQLBackend` over any `database/sql` driver — Postgres/SQLite/MySQL — the caller registering the driver so the module stays zero-dependency; `OpenLibrary`/`SQLLibrary`/`Compose`) ✅ `session_store` ✅ `run` (as the `ear` CLI: run/repl/inspect/trail/usage/verify/kernel, governed exit codes) ✅ `mcp_client` (JSON-RPC 2.0 over stdio, single-reader pump, handshake/list/call, tools bound into the governed tool loop) ✅ `mcp_server` (the `## MCP` declaration model, parsed and wired) ⬜ `mcp_command_centre` (needs the unported acc-skills enterprise plane)

**Enterprise-AGI / governance / cognition planes:** ✅ `enterprise` (binds acc-skills' constitutional command centres onto EAR: `ConstitutionalRule`→`Policy` compilation with the AGCC verdict vocabulary (EXECUTE/EXECUTE_WITH_ADVISORY/CONSTRAIN/DEFER/ESCALATE/HALT) mapped onto the one governance gate — HALT/DEFER/ESCALATE enforced through `Governor`, advisories recorded not gated, nothing an author wrote dropped; `Constitution.ToPolicyMarkdown` round-trips through the loader unchanged; `CommandCentreBackend` adapts a centre's `state/*.json` to `CatalogueBackend`, punctuation-insensitive resolution, the ledger never adapted as state; `CommandCentre.Bind` attaches at runtime/tool/named-workflow scope and wires the governance-plane specializations (AECC envelope registry, ATC adversarial hook, AKC knowledge gate, ARC epistemic auditor, AAWDFC legitimacy gate + coder, ALCC learning loop) each honoring an author-declared threshold from the centre's own state; `MirrorAudit` folds a centre's ledger onto the one spine; `BindCommandCentres` governance-plane first) ✅ `authority` (capability envelopes: certify/probation/suspend/revoke/reinstate, HMAC-signed tamper-evident records, a non-waivable floor plus reason-first scope/tier, enforced through the one governance gate via a per-policy `Gate`; revocation immediate, backend-agnostic persistence) ✅ `compiler` (compiles a whole acc-skills command centre into a complete EAR markdown stack the loader reads unchanged: a level-aware heading tree rebuilds the `##`/`###` nesting the flat Section codec loses, `## Capabilities`→`skills.md`, `## Procedures`→`workflow.md` steps delegated to one compiled persona, the constitution→`policy.md` via `Constitution.ToPolicyMarkdown`, `references/*.md`→`knowledge/`, SKILL.md frontmatter org context→`tenant.md`; any other `##` section folds into the persona's instructions as prose (never bullets, which the loader reads as skill references) so nothing an author wrote is dropped; a centre with no procedures still degrades to one runnable delegating workflow; `Compile(verify=true)` loads the written stack so an unresolved cross-reference fails loudly at compile time) ✅ `journey` (durable resumable step-wise walk of the stack, one governed cycle per leg, state a markdown record: crash-and-resume, parks on an approval gate (stamping when + which policies) and releases on a verdict, BLOCKED on a hard block, refuses to resume over a changed stack; `Routes:` judged per leg via `RouteAfterLeg` choosing only authored steps with a revisit budget; `Retries:` budget withper-attempt records then FAILED; markdown `events/` folded into context once each; `Journeys.RunAll` resumes/releases/escalates past a policy's declared deadline — no daemon) ✅ `examiner` (markdown-native evaluation suite: grades each `evaluations/*.md` (`## Expected` prose + `field: value` deliverables + colon-less rubric criteria) via the shared `JudgeDecisionQuality`, offline structural fallback on fields with prose/rubric reported ungraded not faked; `report.md` + timestamped `reports/` archive with a regression diff vs the prior report; `Compare` runs two runtimes and prefers A/B/tie via the new `JudgePreference`, refusing offline; every verdict on the trail) ✅ `knowledge` ✅ `knowledge_governance` (AKC ingestion gate: `KnowledgeGate.Admit` validates a claim's form/source/epistemic quality via `JudgeKnowledgeAdmission` and checks contradiction via `JudgeContradiction` before `Knowledge.AddDocument`; offline a deterministic structural floor stands in — no source or no content refused, a length/sourcing heuristic scores the rest, labelled a fallback; `Retire`/`Supersede` are the lifecycle events; every admission/refusal/retirement on the `ingest` stage) ✅ `evolution` (governed self-modification: `Evolver`/`EvolutionChange`/`EvolutionPolicy`/`EvolutionDeniedError`, default-deny + prohibition-over-allow-list, protected-core floor (`kernel.go`), explanation/approval/sandbox/rollback/evaluation gates in order, rollback on failed-eval or crashed-apply, `LegitimacyJudge` seam; `## Evolution` authored in memory.md → auto-enabled at load) ✅ `evolution_loop` (the capstone: `LearningLoop` (ALCC) turns distilled `Adaptation`s into candidate `EvolutionChange`s, and the concrete `LegitimacyGate` (AAWDFC) judges each fit-to-exist before the Evolver applies it — absolute floor on unexplained changes, model-judged via `JudgeWorkflowLegitimacy` above it, offline structural fallback; satisfies the `LegitimacyJudge` seam `Evolver.Propose` consults) ✅ `optimizer` (dev-time native instruction/skill-prompt refinement from the runtime's own artifacts: `TrainsetFromTrail` reads deliberation records from the JSONL trail, `VerdictsFromDocuments` reads reviewer-labelled decision docs, `Refine`/`RefineSkill`/`Search` reflectively rewrite via the new `RefineInstruction` signature graded by the shared `JudgeDecisionQuality` metric, `SelectDemos`/`PersistSkill`/`Save`+`LoadInstructions`; **`refinement.go` registry** bridges the typed-`Signature` reconception so a refined instruction takes effect on the live pipeline — the piece the DSPy redesign lacked) ✅ `acquirer` (the runtime lists/inspects/grows its own toolset: `ListTools`/`ViewTool`/`CreateTool`/`RetireTool` over the strategy's declared tools, persisted to `.ear/tools.md` via the Section codec (append active / mark retired), confined inside the Sandbox when one governs the runtime else the stack-level `ToolsPath`; declaring never auto-binds; only `origin:acquired` tools are retirable; governed as a `tool_adapter` change by any enabled `EvolutionPolicy`; `AsTools` for the live loop; `LoadAcquiredTools` merges on load with memory.md winning clashes) ✅ `coder` (governed runtime self-coding: model authors a stdlib-only Python capability (`AuthorCode` signature), a deterministic floor validates it via python3's `ast.parse` — parses + no exec/eval/compile/`__import__`, running no code — a fail-closed beyond-suspicion model review (`JudgeCodeReasonable`) clears it, it is trialled and later invoked only as a subprocess inside the Sandbox, and Install walks the Evolver gate with the trial as evaluation and rollback off disk + unbind; model-authored code never runs in-process) ✅ `epistemic` (ARC reasoning-quality audit: scans the trail's own deliberation/decision/explanation records for biased premises and unsupported assumptions via the new `JudgeReasoningQuality`, records **advisories** (never blocks) on the `epistemic` spine, and escalates a run of flags past a threshold as a systematic pattern; offline it records an honest non-audit rather than a clearance nobody reasoned to) ✅ `adversary` (ATC adversarial pass: `IsFlagged` triggers on high-stakes/irreversible context or a probationary acting agent (AECC registry) else the model's `FlagForAdversarialReview`; `AdversarialReview.Review` runs the `AdversarialChallenge` (challenge/defense/verdict uphold|escalate|overturn) with a conservative offline fallback that escalates a low-confidence flagged action, never silently upholds; unparseable verdict escalates; `ReviewFlagged` records even a not-flagged decision) ✅ `panel` ✅ `goal` (autonomous-continuation loop: GoalKeeper.Pursue drives a plain-English completion condition cycle after cycle, judged after each cycle by JudgeGoalProgress into one of five typed blockers -- only goal_not_met_yet continues, the rest are terminal; bounded in code by a max-continuations cap and a no-progress breaker on repeated identical verdicts; a governance stop maps without special-casing (approval gate -> needs_user_input, any other block -> run_failed); offline stops ungraded after the first cycle rather than fabricating satisfaction) ✅ `spawner` ✅ `tool_binder` ⬜ `tools_cli` ⬜ `exchange` ⬜ `thrift` ⬜ `carbon` ⬜ `energy` ⬜ `hardware` ⬜ `caveman` ⬜ `router` ✅ `identity` (Claim + tenant boundary, carried on `context.Context`) ✅ `task` (as `kernel.Task`)

**Reconceived / already covered:** 🔵 `parallel` → `parallelMap` · ✅ `approval` → `ApprovalVerdict`

---

## Recommended next order

1. ~~One `Stage` seam~~ ✅ **done** — the composable pipeline wires 9 of 13 signatures.
2. ~~Contract extraction~~ ✅ **done** — extract + `JudgeContractConformance` + hinted retry wired into the formalize stage; conformant data reaches the decision's evidence.
3. ~~LLM memory/adaptation~~ ✅ **done** — `SummarizeHistory` + `DistillInsight` wired with digest/most-common fallbacks.
4. ~~Dollar costing~~ ✅ **done** — `## Pricing` parsed, `Strategy.Dollars`, `~$X` on the usage record; plus a non-blocking `BudgetMonitor`.
5. ~~Tooling~~ ✅ **done** — governed tool binder + native reasoner tool-use loop (slices 1-2).
6. ~~Persistence~~ ✅ **done** — `SessionStore` (markdown + JSON codecs) with `## Cross-Session Data` authored path, restore-before-first-cycle + save-after-each-cycle wiring.
7. ~~Kernel~~ ✅ **done** — the control plane: process table, run queue, idle loop, `## Scheduled Work` authored in memory.md, `identity.Claim` enforced at the cycle boundary, `ear kernel` running it persistently.
8. ~~Server~~ ✅ **done** — the Kernel reachable over the network: instances
   created, work submitted, gates approved and trails read over HTTP, with
   auth, confinement and the tenant boundary all enforced at the door.
9. ~~MCP~~ ✅ **done** — `## MCP` declarations parsed, `McpClient` speaking
   JSON-RPC 2.0 over stdio, and `Runtime.ConnectMCP` binding a declared
   server's tools into the same governed tool loop as native tools.
10. ~~Store~~ ✅ **done** — a reusable library of named objects, one markdown
    file each, composable into any number of stacks; tested to produce the
    same governed outcomes as the stacked loader.
11. ~~Monitor/dashboard~~ ✅ **done** — one health model (`InspectFleet`,
    `InspectRuntime`, `InspectTrailFile`), a worst-first terminal frame
    (`ear monitor`), and the same model as `GET /fleet` JSON; a browser board
    is a rendering task on top, not a new source of truth.
12. Then the remaining category-B planes as needed (`mcp_command_centre` and
    the Enterprise-AGI plane, both large and scoped separately).

**Verification.** The whole repo is verified on Go 1.26.5: `go build ./...`,
`go vet ./...`, `gofmt -l .` all clean, `go test ./...` and `go test -race
./...` green across both packages, and the two benchmarks run. A ✅ above means
tested in that sense, and CI re-runs all of it on every push.

The example stack ships in `examples/credit_risk_stack`, so `loader_test.go`
drives the real authored markdown — parser, loader, policy wiring and pipeline
— end to end on every run. A missing fixture is a hard failure: those two tests
spent the period after this repo was extracted silently skipping, and coverage
should not be able to disappear while the suite still reports ok. No test in
the suite skips.

_Last reviewed: the Kernel slice — control plane, identity boundary, authored schedule._
