package pipeline

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"strings"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/changes"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/gotools"
	"github.com/reusee/tai/logs"
	"github.com/reusee/tai/nets"
	"github.com/reusee/tai/records"
	"github.com/reusee/tai/tree"
)

const TheoryOfContextPhilosophy = `
Context and generation are staged. The initial context is an outline, the
model fetches the detail it needs, and the task advances over multiple
rounds: a generation is a unit of work, and the run is a sequence of
generations.

Outline-first construction: the initial context carries the declaration
surface — go doc output for focus packages — together with theory
constants and code comments that state design intent, system prompts, task
instructions, and file name listings. Implementation bodies enter the
initial context only where the visibility allocation admits them (see
gotools.TheoryOfVisibilityAllocation), so the outline is an index from
which every detail is reachable, not a summary that hides what it omits.

On-demand context fetching: the model fetches the detail it needs. A
go-src block resolves symbol declarations to source with a references
report; an ingest block reads files, expands globs, queries the language
server, or fetches network resources. Fetched content arrives as user
content in the next round, so a fetch is one round of the staged path: the
model descends from the known index into the implementation it needs, and
the fetched material stays in the accumulated state for the later rounds
of the run.

Multi-round generation as the execution model: component-triggered rounds
(go-src, ingest, shell, go-test), continue blocks, retry rounds, and idle
rounds all advance the same run. The loop
executes tasks; it is not a chatbot.

One generation, many blocks: a single response may carry any number of
blocks — change, shell, go-test, go-src, ingest, continue, and the other
component kinds — because the block protocol is not a tool-call protocol.
No round trip is paid per block: the model emits every block it intends in
one response, the loop processes them all, and the outcomes arrive
together in the next round's user content. Batching lets one generation do
the work of many tool-call exchanges, so a run completes more per round
and needs fewer rounds overall.

Architectural constraints:

- No long conversations. The system accumulates no dialogue across tasks;
  each invocation builds fresh context from the filesystem state. The ai
  command's interactive mode lets the user type messages across turns, but
  each turn sends the full accumulated context, not a compressed fragment.

- No conversation compression. Old dialogue is never summarized to free
  token budget; context is managed solely by pruning, staging, and
  deterministic file ordering. Handoff (TheoryOfHandoff) condenses
  truncated output for one-shot error recovery, not persistent history.

- No blind exploration. The initial context always carries the complete
  declaration surface, so the model never starts from nothing;
  implementation source is fetched on demand from that known surface, and
  ingest blocks serve context unavailable at construction time (network
  fetches, glob expansion, files outside the loaded set). A fetch is a
  targeted pull from a known index, not a search in the dark. See
  gotools.TheoryOfContextStrategy.

Features assuming a long-conversation model — dialogue-grown context, turns
summarized to free budget, conversation history as knowledge base — violate
this philosophy and are out of scope.
`

const TheoryOfLoops = `
The pipeline unifies the generation loop pattern across all generation
commands (the auto-detected default, ai, next). The core pattern:
1. Wrap state with ParserState to collect blocks during streaming
2. Execute the phase chain until done
3. Unwrap ParserState to get the final state and collected blocks
4. Process collected blocks through components (if any)
5. Repeat until no components trigger or MaxGenerations is reached

Run is exposed as a tree iterator: func(ctx, opts, result *Result)
iter.Seq2[*tree.Tree, error]. The result is filled incrementally as
the run proceeds; every notable occurrence — attempt lifecycle
(start, completion, truncation), retry decisions and handoffs,
synthesized completion summaries, per-attempt token usage,
component-triggered and idle continuations — is first recorded as an
event node in the session tree and then the full tree is yielded the
moment its facts are known (see TheoryOfLoopEvents). The terminal
error, if any, arrives with the final yield's error component when
the run stops. Callers may suspend and resume the run via iter.Pull2,
inspecting the result between pulls.

A generation is one pass through the user-driven loop: the model
generates, the summary and parts are collected, and component output (or
an idle handler) may schedule the next generation. A retry is a
re-execution of the phase chain within the same generation, triggered by
a missing completion (no summary block) or an error after content
output; each re-execution is a new attempt, up to the retry budget.
Attempt numbering is session-wide — retries and the attempts of later
generations continue the sequence instead of restarting at 1 (see
TheoryOfLoopEvents) — and retries count as attempts in attempt
statistics.

A goal loop enables the first-attempt abandonment policy (see
TheoryOfFirstAttemptAbandonment): an attempt that needs a handoff, a
retry, or a correction round is abandoned when it is the run's first
attempt — no handoff request, no retry attempt, no correction round —
the run ends at once, and the caller retries the whole task from a
fresh context. The terminal error is FirstAttemptAbandonedError, or the
cause's own terminal type when it has one — a disk change keeps
DiskChangeHandoffError, an exceeded context window keeps
ContextExceededError — so the caller applies that cause's own feedback
and counting rule. Attempts after the first keep every recovery path
below.

Retry on missing completion and handoff: an attempt without a summary
block — whether the generation limit truncated the model mid-stream
before its closing summary block, the model emitted a summary and
continued until cut off, or the model ended its response without one —
or with an abnormal finish reason (e.g., "length" from max-token
truncation), is retried from the original pre-generation State. Output
at or below the handoff threshold — thoughts and body text together
with the output of the attempt's block processing — is retried
verbatim: the original State is resent with no feedback appended,
because prefix caching makes the resend cost only the output while a
handoff would add a generation (see TheoryOfHandoff). Truncation often
happens because the model attempted too many changes in a single turn.
When output exceeds the threshold, the handoff process creates a
self-contained summary carrying forward established conclusions,
attempted changes, and task-partitioning guidance. The retry user
prompt explicitly instructs the model to partition extensive
modifications: implement an initial manageable subset of changes in the
current response, end with a summary block, and use a continue block to
carry over the remaining work into subsequent generations, preventing
repeated truncation loops. See TheoryOfHandoff.

The summary block is non-negotiable: every attempt that ends without a
summary block is retried when RetryOnMissingCompletion is enabled,
including attempts whose blocks trigger components (ingest, shell,
continue, go-test, go-src). No block kind replaces or implies the
summary. Above the handoff threshold the retry feedback names the
violation — missingSummaryRetryPrefix when the response simply ended
without the summary block, incompleteOutputHandoffPrefix when the
finish reason shows truncation — states the attempt number, and
instructs the model to re-emit every block it intends to take effect
together with the summary block, because the failed attempt's blocks
were discarded.

A missing-summary retry whose output exceeds the threshold also reports
that attempt's parse errors and unavailable kinds, subject to the shared
correction budget. Its parse-error notice follows the retry's
re-emit-every-intended-block rule; the ordinary correction path keeps
its warning against re-emitting applied blocks. The discarded attempt
is not decided a second time.

When the retry budget is exhausted and the final attempt still lacks a
summary block, the loop synthesizes a summary from the generation's
output and appends it to the state as a summary block, so the generation
has a completion signal for the attempt statistics and the display
front-end's Tree tab. The synthesis applies to every exhausted
generation whose output exceeds the handoff threshold, including
generations whose blocks trigger components.

Retry on error: an error after content output retries. Output above the
handoff threshold retries from the state that includes the partial
output, appending the error context and the handoff summary as user
content; output at or below the threshold retries verbatim from the
pre-generation state with no feedback appended (see TheoryOfHandoff).
Errors before any content output do not retry.

Context-exceeded termination: an attempt whose error reports that the
request exceeded the model's context window (generators.IsContextExceeded)
is not retried — the same messages exceed the window again, and the
retry feedback grows the input further. The loop condenses the
interrupted output into a handoff when one is available and ends the run
with a ContextExceededError; the goal runner hands it to the next loop,
whose fresh scope rebuilds a smaller context. See
TheoryOfContextExceededHandoff.

When a retry carries feedback (output above the threshold), the feedback
states the current attempt number (e.g., "retry attempt 1 of 3") so the
model knows how much budget remains and can prioritize correcting the
error.

Continuity after correction: both the error-retry feedback
(errorRetryPrefix, covering change-block apply errors) and the
block-correction feedback (formatParseErrors, formatUnknownKindFeedback)
instruct the model to resume the original task after fixing the fault.
The correction round is part of the same generation flow, not a fresh
start: a model that fixes the block, emits the summary, and stops ends
the generation with only its summaries as cross-loop context, so in goal
mode the next loop restarts from a nearly empty picture — the observed
"forgot the task" failure. The correction feedback therefore carries
the resume directive verbatim in the same note.

Unknown-block-kind correction: an attempt that completes with collected
blocks whose kind the session cannot process — an unknown kind, a kind
disabled by configuration, or a kindless block — triggers a correction
round when RunOptions.KnownBlockKinds is configured, mirroring the
parse-error feedback: the loop reports the unprocessed blocks
immediately after the attempt and instructs the model not to re-emit
them (the kind itself is the fault), to use the kind's stated
replacement behavior, and to resume the original task. The two
categories share one correction decision and one budget; see
TheoryOfUnknownBlockKinds.

Applied change blocks are recorded in the session tree; see
TheoryOfSessionTree and TheoryOfStreamingApply.
`

const TheoryOfUsageLogging = `
The token usage of each generation attempt is recorded by the Run loop
itself, not by individual commands. After each attempt, the usage record
carries the 1-based attempt number and the prompt, cached, completion,
and thought token counts from the attempt's final usage. The record is
written as a usage event node in the session tree — the single display
source for a live consumer; the display front-end's Tree tab renders
its usage line from the node's content — and to a "usage" log entry, so
every generation command — the auto-detected default, ai, next, ping —
shows token consumption in its logs and in the TUI's Logs pane. An
attempt that ends with an error carries an outcome marker ("error" in
the log entry, in the usage node's content, and in the rendered line's
"(error)" suffix), so token consumption is traceable for every attempt,
including retries. Attempts that record no token usage emit nothing.

Requests measure speed onto the final usage (see
generators.TheoryOfUsageTiming): the loop appends the one-decimal key
tokens_per_second to the usage log entry — and ttft_seconds as well
when a first-token measurement exists, which only streaming requests
carry — and the usage node's content ends with the same fragment
rendered by generators.Usage.SpeedSuffix. Unmeasured usages carry
neither key nor fragment, so nothing prints zeros. The statistics table
keeps count-only columns and takes its duration from the loop's own
clock, not from these per-request measurements.

The usage is extracted by scanning the state's contents appended since
the start of the attempt and taking the final Usage part, rather than
summing intermediate usage snapshots that may be emitted by streaming
providers (e.g., Gemini's streaming UsageMetadata).
`

const TheoryOfRunCancellation = `
Cancellation theory: the run's context is the cancellation channel of
an exiting session. When a cancelled generation fails its phase chain,
the loop ends the run through its ordinary failed-attempt path: the
attempt's already-received output — the text and reasoning the generation
appended before the cancellation — joins the session tree as the attempt's
model and thoughts nodes, the attempt usage is recorded with the error
outcome, and the run's terminal error is the context error. The record
therefore holds what the model had produced when the user quit, and the
recorder closes the session on the same error.

The loop does not special-case cancellation: the recovery steps — the
retry attempt, the handoff request, the correction round — serve a
session that continues, and a cancelled session has no successor. The
canceller suppresses them outside the loop by wrapping the options:
while the context is cancelled, RunOptions.Handoff returns the context
error instead of requesting a summary,
RunOptions.OnAttemptTruncated returns it to break the retry loop after
the interrupted attempt, and RunOptions.OnPhaseError returns the state
unchanged instead of condensing the interrupted output through a
recovery handoff request. The display normalizes the terminal error to
the cancellation itself, so a quit is distinguishable from a failure.

A confirmed quit does not wait for the run iterator when block processing
ignores cancellation. The display restores the terminal immediately; any
tree writes and recorder session end that the cancelled run has already
completed remain recorded. See cmd/tai.TheoryOfTUIExit.
`

const errorRetryPrefix = "[System note: An error occurred: %s. This is retry attempt %d of %d. The failed attempt's output was discarded — its structured blocks were NOT applied. If the intended modifications are extensive, partition the work across multiple rounds using continue blocks rather than emitting all changes at once. Re-emit every block you intend to take effect, then correct the issue and continue the ORIGINAL task: the retry exists only to repair this error, not to restart the work — resume the original task exactly where the failed attempt stopped, continue the remaining work, and do not treat the correction itself as the task's completion.]\n\n"

const defaultMaxRetries = 3

// maxParseErrorCorrections bounds the number of corrections that feed
// parse errors back to the model for self-correction. The bound is
// cumulative per run: it resets only when a generation produces no
// parse errors, so a model that persistently emits malformed blocks
// cannot restart the correction cycle indefinitely when other
// components keep triggering generations. When the bound is reached,
// feedback stops and the uncorrected parse errors are recorded in
// Result.ParseErrors. See TheoryOfLoops.
const maxParseErrorCorrections = 3

const incompleteOutputHandoffPrefix = "[System note: The previous generation was truncated before completion. This is retry attempt %d of %d. The truncated output was discarded and will not appear in history — its structured blocks were NOT applied. Truncation typically occurs when attempting too many changes in a single response, exceeding the output limit. If the planned modifications are extensive, do NOT attempt to emit all changes at once. Instead, partition the work: implement a manageable initial subset of change blocks in this round, and use a continue block to carry over the remaining tasks into subsequent rounds. Re-emit every block you intend to take effect in this round. Nothing in the interrupted attempt was completed: changes are atomic, so there is no completed work on disk, and no next step to carry forward without implementation. Below is the self-contained handoff summary from the previous attempt, preserving its valuable thinking: discoveries, insights, analysis, decisions, and attempted changes. Use it as reference to partition and guide your work, but continue to think for yourself: the handoff does not replace your own reasoning, and you must still analyze the problem and decide how to proceed.]\n\n"

const missingSummaryRetryPrefix = "[System note: Your previous response ended WITHOUT the required summary block. This is retry attempt %d of %d. The summary block is MANDATORY in every response: it is the completion signal the system uses to verify that generation ended normally and followed the rules. No other block — change, shell, go-test, go-src, ingest, continue — replaces or implies it. The previous attempt was discarded: its structured blocks were NOT processed. Re-emit every block you intend to take effect, then close the response with a summary block (a \"- \" bullet list of what was done; \"No changes were needed.\" when nothing was done). Never end a response on any block other than the summary block.]\n\n"

// StateDecorator wraps a generation state before the loop starts,
// returning a new state that observes or modifies the original. The
// decorator is applied after interaction recording, so it sees every
// subsequent content append. Multiple decorators are applied in order,
// each wrapping the state produced by the previous one. See
// RunOptions.StateDecorators.
type StateDecorator func(generators.State) generators.State

// Run executes generations in a loop. Each generation wraps
// the state with ParserState, executes the phase chain (retrying
// incomplete attempts as further attempts within the generation),
// processes blocks via components, and continues if a component
// triggers a new generation. When Components is empty, no component
// processes blocks and the loop ends after one generation, unless
// correction feedback for unprocessable output continues the loop.
// The result is filled into
// result as the run progresses; every notable occurrence — attempt
// lifecycle (start, completion, truncation), request parameters,
// retries and handoffs, synthesized completion summaries, attempt
// finish reasons, per-attempt token usage, and component-triggered or
// idle continuations — is first recorded as an event node in the
// session tree and then the full tree is yielded, the moment its facts
// are known, with the terminal error, if any, arriving with the final
// yield's error component. Every yield carries the whole tree, so a
// consumer renders — and projects — the same tree the pipeline writes,
// with no separately maintained display state. Callers may suspend and
// resume the run via iter.Pull2, inspecting the result between pulls.
// See TheoryOfLoops and TheoryOfLoopEvents.
type Run func(ctx context.Context, opts RunOptions, result *Result) iter.Seq2[*tree.Tree, error]

// generationResult is the outcome of one generation: the updated
// state, the generation's summary, and the parts that determine whether
// the next generation starts. The parts are the generation's return
// value: when continueNext is true, they are appended to the state as
// user content and the next generation begins. See TheoryOfLoops.
type generationResult struct {
	state        generators.State
	summaries    []string
	parts        []generators.Part
	continueNext bool
	// finalBlocks is set when the generation ends the run: the loop
	// ends with these blocks as the result.
	finalBlocks []blocks.Block
}

// loopState holds the mutable state of a generation loop run. The main
// loop in Run executes generations via runGeneration; the state here is
// updated by each generation and carried into the next. Every event
// write yields the full session tree through the guarded
// emitTree/emitTerminalTree methods: after the consumer stops, further
// yields are dropped so the loop's bookkeeping can still complete. See
// TheoryOfLoops and TheoryOfLoopEvents.
type loopState struct {
	ctx     context.Context
	opts    RunOptions
	result  *Result
	yield   func(*tree.Tree, error) bool
	stopped bool
	state   generators.State

	// recorder writes the run's session tree operation stream when this
	// run owns the recording session — a fresh run; a goal loop's
	// continuation leaves session ownership to the runner, which
	// attached the sink and opened the session before the loop. A nil
	// recorder records nothing. See
	// records.TheoryOfInteractionRecording.
	recorder *records.Recorder
	// eventSink buffers the generator-level api_error events written by
	// the generators of the run's scope. The loop drains it after each
	// attempt's phase chain and at the run's end, recording every
	// buffered event as a session-tree event node of the same type. A
	// nil sink drains nothing. See generators.TheoryOfEventRecorder.
	eventSink *generators.EventSink

	// attempt is the 1-based attempt number of the attempt being
	// executed: it increments across every attempt of the run and,
	// because a continued run resumes the number from the goal's
	// session tree, across the goal's loops as well, so
	// component-triggered generations, idle-handler inputs, and later
	// loops continue the sequence instead of restarting at 1.
	// attemptInGeneration is the attempt's position within its
	// generation's retry budget (1-based), pairing with maxRetries for
	// the truncated and retry budget lines carried in event node
	// contents. See TheoryOfLoopEvents and TheoryOfSessionTree.
	attempt             int
	attemptInGeneration int
	// attemptsInRun counts the attempts this run has opened. The
	// first-attempt policy keys on this position, not on the goal-wide
	// attempt number: a continued run seeds attempt from the goal's
	// tree, so its first attempt is numbered above 1 and is still the
	// run's first attempt. See TheoryOfFirstAttemptAbandonment.
	attemptsInRun int

	remainingBlocks []blocks.Block
	maxRetries      int

	parseErrorCorrections  int
	uncorrectedParseErrors []*blocks.BlockParseError
	skipOnAttemptStart     bool

	runErr error

	// logger records the aggregated token usage of each attempt as a
	// "usage" log entry; the usage event node in the session tree is
	// the display source for a live consumer such as the TUI's Tree
	// tab. The logger is dscope provided, captured by the Run provider.
	// See TheoryOfUsageLogging.
	logger logs.Logger

	// temperatureFlag and effortFlag carry the dscope-resolved
	// temperature and reasoning-effort flag values, captured by the Run
	// provider. The generator node's content resolves the effective
	// generation parameters from the generator spec and these flag
	// overrides, mirroring the generators' flag-over-spec precedence.
	// See TheoryOfLoopEvents.
	temperatureFlag generators.TemperatureFlag
	effortFlag      generators.EffortFlag

	// sessionTree is the immutable session tree the loop owns: every
	// operation of the run — initial input, responses, summaries,
	// blocks, results, feedback, and the loop's own event nodes — is
	// written as a node, and every write is yielded as the full tree.
	// It never joins the generators.State chain. See
	// TheoryOfSessionTree.
	sessionTree *tree.Tree
	// sessionRoot names the node under which this session writes its
	// nodes: the tree's root for a fresh run, the goal run's loop-N node
	// for a continued one. Run sets it from the continuation before the
	// first write. See TheoryOfSessionTree.
	sessionRoot string
	// currentResponse names the response node of the latest successful
	// attempt; block nodes default to it as their parent. See
	// TheoryOfSessionTree.
	currentResponse string
	// currentAttempt names the session-tree node of the attempt being
	// executed; the attempt's response, summaries, blocks, errors, and
	// events hang under it, together with the user prompts the attempt
	// consumes (the queued inputs flushed when it opens). Written at
	// each attempt's start, before the attempt's first node. See
	// TheoryOfSessionTree.
	currentAttempt string
	// pendingUserInputs queues the user-prompt nodes of requests not
	// yet made: the run's initial input, plus every round feedback and
	// idle input produced after an attempt. Each entry joins the
	// attempt node that consumes it, written when the attempt opens;
	// inputs still queued when the run ends join the session parent.
	// See TheoryOfSessionTree.
	pendingUserInputs []pendingUserInput
	// namingErrs holds the latest attempt's session-tree naming errors,
	// consumed by the shared block-correction decision and cleared
	// after it. See TheoryOfSessionTree and TheoryOfUnknownBlockKinds.
	namingErrs []string
}

// buildContinueReason describes why the generation loop continues to
// the next generation: the kinds of blocks processed by components, the
// parse-error feedback, the unknown-block-kind feedback, or a
// component's state modification. See TheoryOfLoops and
// TheoryOfUnknownBlockKinds.
func buildContinueReason(triggeredKinds []string, parseErrorFeedback bool, unknownKindFeedback bool) string {
	var reasons []string
	if len(triggeredKinds) > 0 {
		reasons = append(reasons, strings.Join(triggeredKinds, ", ")+" blocks")
	}
	if parseErrorFeedback {
		reasons = append(reasons, "parse error feedback")
	}
	if unknownKindFeedback {
		reasons = append(reasons, "unknown block kind feedback")
	}
	if len(reasons) == 0 {
		return "component modified the generation state"
	}
	return strings.Join(reasons, " and ") + " scheduled the next generation"
}

func (ls *loopState) runGeneration() (generationResult, error) {
	var collectedBlocks []blocks.Block
	// prefetchedFutures holds, aligned with collectedBlocks by index,
	// the future of each block whose kind declares a side-effect-free
	// per-block Compute: the computation starts in a background
	// goroutine at parse time, so the read-only fetch overlaps the
	// remainder of the generation, and the component consumes the
	// outcome in block order after the generation ends. The slice
	// resets with the blocks at every attempt, so a failed attempt's
	// futures are discarded with its blocks. See
	// components.TheoryOfReadOnlyPrefetch.
	var prefetchedFutures []components.PrefetchFuture
	// handledBlocks records the blocks the BlockHandler consumed
	// without error during the current attempt: for the change
	// handler, consumption follows a successful application, so this
	// is the applied record driving the session tree's applied result
	// children. It resets with every attempt, so a failed attempt's
	// consumed blocks never reach the tree. See TheoryOfStreamingApply.
	var handledBlocks []blocks.Block
	var generationSummaries []string
	var generationParseErrors []*blocks.BlockParseError
	phaseState := ls.state
	var generationErr error

	// computes maps the kinds with a side-effect-free per-block
	// computation declared by the session's components: a parsed block
	// whose kind has an entry is prefetched at parse time. See
	// components.TheoryOfReadOnlyPrefetch.
	computes := ls.opts.Components.Computes()

	// attemptBase is the content count at the start of the current
	// attempt: the window for the finish-reason extraction, the
	// incomplete-output extraction, and the handoff usage injection.
	// It is reassigned at the top of every attempt and read by the
	// post-loop tails (synthesis, usage recording) scoped to the
	// final attempt. See TheoryOfLoops and
	// TheoryOfHandoffUsageAccounting.
	attemptBase := generators.CountContents(ls.state)

	// Inner retry loop: each iteration is one attempt, opened by the
	// attempt structure node immediately before its work — including
	// retries, so every attempt's opening is recorded the moment it
	// begins. The attempt number is session-wide: it increments on
	// every attempt and never resets across generations;
	// attemptInGeneration records the position within this
	// generation's retry budget. See TheoryOfLoops and
	// TheoryOfLoopEvents.
	for retry := 0; ; retry++ {
		ls.attempt++
		ls.attemptInGeneration = retry + 1
		attemptBase = generators.CountContents(ls.state)
		collectedBlocks = nil
		handledBlocks = nil
		generationParseErrors = nil
		prefetchedFutures = nil

		// Attempt open: write the attempt structure node with the user
		// prompts the attempt consumes and notify the per-attempt hook
		// (e.g., the attempt timer). The file store needs no reset
		// here: generating from a state rolls the bound store back to
		// that state's version (see
		// changes.TheoryOfFileStoreBinding). Only the generation's
		// first attempt honors the parse-error correction path's skip;
		// retries call the hook unconditionally. See
		// TheoryOfLoopEvents and TheoryOfSessionTree.
		ls.writeAttemptNode()
		if ls.opts.OnAttemptStart != nil && (!ls.skipOnAttemptStart || retry > 0) {
			ls.opts.OnAttemptStart()
		}

		// The generator node precedes the attempt's request: it
		// carries the generator spec the attempt runs on — the model
		// and the effective temperature, reasoning effort, and token
		// limits — resolved from the spec with the flag overrides,
		// mirroring the generators' flag-over-spec precedence. Unlike
		// the generators' "generating" log, which records the spec's
		// effort even when the flag overrides it, the node's content
		// reports the values the request actually carries. The loop
		// cannot see retries internal to the generator's Retrier: one
		// loop attempt may cover several API calls. See
		// TheoryOfLoopEvents.
		if ls.opts.Generator != nil {
			ls.writeEventNode(tree.TypeGenerator, describeGenerator(
				ls.opts.Generator.Spec(),
				ls.temperatureFlag,
				ls.effortFlag,
			))
		}

		// Create parser handler that collects blocks and
		// optionally invokes the caller's BlockHandler.
		parserHandler := func(block blocks.Block) error {
			if ls.opts.BlockHandler != nil {
				consumed, err := ls.opts.BlockHandler(block)
				if err != nil {
					return err
				}
				if consumed {
					handledBlocks = append(handledBlocks, block)
					return nil
				}
			}
			// Parse-time prefetch: a block whose kind declares a
			// side-effect-free per-block Compute starts in a
			// background goroutine now, so the read-only fetch
			// overlaps the remainder of the generation. The future is
			// stored aligned with the collected block; the component
			// consumes it in block order after the generation ends.
			// See components.TheoryOfReadOnlyPrefetch.
			var future components.PrefetchFuture
			if compute, ok := computes[block.Kind]; ok {
				future = components.StartPrefetch(func() components.Prefetched {
					parts, err := compute(ls.ctx, block, ls.opts.Root, ls.opts.HTTPClient)
					return components.Prefetched{Parts: parts, Err: err}
				})
			}
			collectedBlocks = append(collectedBlocks, block)
			prefetchedFutures = append(prefetchedFutures, future)
			return nil
		}

		// Wrap state with ParserState.
		parserState := blocks.NewParserState(ls.state, parserHandler)
		wrappedState := generators.State(parserState)

		// Build and execute phase chain.
		phase := ls.opts.PhaseBuilder(ls.opts.Generator)
		for phase != nil {
			var err error
			phase, wrappedState, err = phase(ls.ctx, wrappedState)
			if err != nil {
				generationErr = err
				break
			}
		}

		// Unwrap ParserState to get the base state. A phase may
		// return a nil state on error; fall back to the pre-phase
		// state so OnPhaseError receives a valid state rather
		// than a nil pointer that would cause a panic.
		if wrappedState == nil {
			phaseState = ls.state
		} else if ps, ok := generators.As[*blocks.ParserState](wrappedState); ok {
			phaseState = ps.Unwrap()
			// Collect parse errors from the stream so they can be
			// fed back to the model for self-correction.
			// See TheoryOfParseErrorCollection.
			generationParseErrors = ps.ParseErrors()
		} else {
			phaseState = wrappedState
		}

		// The chat phase reads the user's input inside the phase chain
		// and the same attempt's next generate pass consumes it, so the
		// input's node joins the CURRENT attempt — the one that consumes
		// it — not a later one. The delta cannot double-record a queued
		// input: the initial input and every round feedback precede the
		// attempt's base, and the idle handler appends after the phase
		// chain ends. See TheoryOfSessionTree.
		if text := extractUserTextsSince(phaseState, attemptBase); text != "" {
			ls.writeAttemptUserInput(text)
		}

		// The attempt's finish reason is the model output's completion
		// signal: it joins the session tree as a finish message node —
		// every attempt's, including attempts that later fail — and
		// feeds the completion check below. Recorded immediately when
		// known. See TheoryOfLoopEvents.
		finishReason := extractFinishReason(phaseState, attemptBase)
		if finishReason != "" {
			ls.writeEventNode(tree.TypeFinish, "finish: "+finishReason)
		}

		// Generator-level events buffered during the attempt's phase
		// chain (api_error) join the tree as event nodes of the same
		// type, immediately after the attempt's other facts.
		// See generators.TheoryOfEventRecorder.
		ls.drainEventSink()

		if generationErr != nil {
			// The first-attempt policy abandons the run before any
			// recovery request: no handoff, no retry attempt, and no
			// disk-change or context-exceeded handoff wrapping. The
			// next goal loop retries from a freshly assembled context.
			// See TheoryOfFirstAttemptAbandonment.
			if ls.abortsOnFirstAttempt() {
				return generationResult{state: phaseState}, ls.abandonFirstAttempt(
					phaseState,
					attemptBase,
					"the first attempt failed with an error",
					generationErr,
				)
			}
			// A disk-change failure cannot be repaired by retrying
			// the attempt: the in-memory snapshot no longer matches
			// the disk, so the retry would compute changes against
			// the same stale content. End the run with a handoff
			// error; the goal runner carries it into the next loop,
			// which reloads the filesystem. See
			// TheoryOfDiskChangeHandoff.
			var diskChanged *changes.DiskChangedError
			if errors.As(generationErr, &diskChanged) {
				return generationResult{state: phaseState}, ls.endOnDiskChange(generationErr, phaseState, attemptBase,
					ls.handoffOutputText(phaseState, attemptBase, prefetchedFutures))
			}
			// A context-exceeded failure cannot be repaired by
			// retrying the attempt: the same messages exceed the
			// window again, and a retried generation appends handoff
			// feedback that grows the input further. End the run with
			// a handoff error; the goal runner carries it into the
			// next loop, whose fresh scope rebuilds a smaller context.
			// See TheoryOfContextExceededHandoff.
			if generators.IsContextExceeded(generationErr) {
				return generationResult{state: phaseState}, ls.endOnContextExceeded(generationErr, phaseState, attemptBase,
					ls.handoffOutputText(phaseState, attemptBase, prefetchedFutures))
			}
			// Retry on any error when content was output during
			// the attempt. Output above the handoff threshold retries
			// from the state that includes the partial output with
			// error context and handoff feedback; output at or below
			// the threshold retries verbatim from the state the failed
			// request was sent with, with no feedback appended, since
			// prefix caching makes the resend cost only the output
			// (see TheoryOfHandoff). Errors that occur before any
			// content is output do not trigger retry. See
			// TheoryOfLoops.
			if ls.opts.RetryOnError && retry < ls.maxRetries {
				prevCount := attemptBase
				if generators.CountContents(phaseState) > prevCount {
					// Record the retry decision as an event node,
					// immediately, and record the failed attempt's
					// produced content as its own nodes before the
					// handoff request: the record keeps the attempt's
					// reasoning trace and body text, not only the
					// handoff's condensation of them. The recording is
					// idempotent, so a later terminal error does not
					// duplicate it. See TheoryOfLoopEvents and
					// TheoryOfSessionTree.
					ls.writeEventNode("retry", fmt.Sprintf("retry attempt %d/%d: %v",
						retry+1, ls.maxRetries, generationErr))
					ls.recordFailedAttemptTree(phaseState, attemptBase)

					// Output at or below the handoff threshold is
					// retried verbatim from the pre-request state: no
					// feedback or error text is appended. The
					// pre-request state is the loop state the attempt
					// started from, which is not replaced by the
					// partial state here. The measured output counts
					// the attempt's block-processing output with the
					// model's output, because the retry discards that
					// work. See TheoryOfHandoff.
					incompleteText := attemptOutputText(phaseState, prevCount, prefetchedFutures)
					if !shouldHandoff(incompleteText) {
						ls.recordAttemptUsage(phaseState, attemptBase, "")
						if ls.opts.OnAttemptTruncated != nil {
							if rerr := ls.opts.OnAttemptTruncated(phaseState, ls.state, ""); rerr != nil {
								generationErr = rerr
								break
							}
						}
						generationErr = nil
						continue
					}
					ls.state = phaseState

					var retryParts []generators.Part
					retryParts = append(retryParts, generators.Text(
						fmt.Sprintf(errorRetryPrefix, generationErr.Error(), retry+1, ls.maxRetries)))

					// For change block apply errors, add specific
					// guidance: the retry discards ALL change
					// blocks from the failed attempt (generating
					// from the retry state rolls the bound file
					// store back to that state's version, see
					// changes.TheoryOfFileStoreBinding), so the
					// model must re-emit every intended change
					// block, correcting the one that failed.
					// See TheoryOfLoops.
					var applyErr *changes.ApplyError
					if errors.As(generationErr, &applyErr) {
						retryParts = append(retryParts, generators.Text(
							"\nThe change block that caused the error was NOT applied, and this retry discards ALL change blocks from the failed attempt. Re-emit every intended change block, correcting the one that caused the error.\n"))
					}

					summary := ""
					retryPrompt := ""
					if ls.opts.Handoff != nil {
						// Record the handoff request's start
						// immediately, before the request is
						// sent, carrying the incomplete output
						// it condenses. Handoff event nodes
						// carry the attempt attribution but no
						// budget figures: handoff generation
						// itself retries without an attempt
						// limit, so an "attempt x/y" display
						// would misrepresent it. See
						// TheoryOfLoopEvents and
						// TheoryOfHandoff.
						ls.writeEventNode("handoff-start", "handoff started for the incomplete output:\n\n"+incompleteText)
						handoff, handoffErr := ls.opts.Handoff(handoffInput(incompleteText, ls.sessionTree, ls.sessionParent()))
						if handoffErr == nil && handoff != nil {
							summary = handoff.Summary
							retryPrompt = handoff.Prompt
							// Record the produced handoff: the
							// summary, the request's raw output,
							// and its reasoning. See
							// TheoryOfLoopEvents.
							ls.writeEventNode("handoff", handoffNodeContent(handoff))
							// Account the handoff request's own token
							// spend before the failed attempt is
							// recorded. The window starts at the
							// failed attempt's base, so usage
							// retained from earlier error retries is
							// never re-attributed to this attempt.
							// See TheoryOfHandoffUsageAccounting.
							phaseState = appendHandoffUsage(phaseState, prevCount, handoff.Usage)
						}
						// The handoff request's own generator
						// events (api_error) join the tree
						// before the retry attempt opens.
						// See generators.TheoryOfEventRecorder.
						ls.drainEventSink()
					}

					// Record the attempt's token usage, including the
					// injected handoff spend. See TheoryOfUsageLogging.
					ls.recordAttemptUsage(phaseState, attemptBase, "")

					// Record the failed attempt in attempt statistics
					// so it appears as a separate entry.
					// See TheoryOfAttemptStatistics.
					if ls.opts.OnAttemptTruncated != nil {
						if rerr := ls.opts.OnAttemptTruncated(phaseState, ls.state, summary); rerr != nil {
							generationErr = rerr
							break
						}
					}

					// Append the handoff prompt as the retry user input.
					if retryPrompt != "" {
						retryParts = append(retryParts, generators.Text(
							formatHandoffPrompt(retryPrompt, retry+1, ls.maxRetries)))
					}
					// The retry feedback is a round-triggering
					// feedback: it ends with the session tree
					// outline. See TheoryOfSessionTree.
					retryParts = append(retryParts, treeOutlinePart(ls.sessionTree, ls.sessionParent()))

					var appendErr error
					ls.state, appendErr = ls.state.AppendContent(&generators.Content{
						Role:  generators.RoleUser,
						Parts: retryParts,
					})
					if appendErr != nil {
						break
					}
					// The retry feedback joins the session tree as an
					// input node. See TheoryOfSessionTree.
					ls.writeFeedbackInputNode(retryParts)

					generationErr = nil
					continue
				}
			}
			break
		}

		// Always extract and remove summary blocks from
		// collectedBlocks. Summaries must be available to
		// OnAttemptSuccess regardless of whether retry is
		// enabled. See TheoryOfLoops. The prefetched futures are
		// carried along in lockstep, so each surviving block keeps
		// its own outcome; summary blocks never carry futures, so
		// their positions contribute nil entries only. See
		// components.TheoryOfReadOnlyPrefetch.
		generationSummaries = nil
		var remaining []blocks.Block
		var remainingFutures []components.PrefetchFuture
		for i, block := range collectedBlocks {
			if block.Kind == "summary" {
				generationSummaries = append(generationSummaries, block.Body)
				continue
			}
			remaining = append(remaining, block)
			if i < len(prefetchedFutures) {
				remainingFutures = append(remainingFutures, prefetchedFutures[i])
			} else {
				remainingFutures = append(remainingFutures, nil)
			}
		}
		collectedBlocks = remaining
		prefetchedFutures = remainingFutures

		// If retry is disabled, we're done with this generation.
		if !ls.opts.RetryOnMissingCompletion {
			break
		}

		// Check for completion: the summary block is the only
		// completion signal — no other block kind (ingest, shell,
		// continue, go-test, go-src) completes an attempt — and an
		// abnormal finish reason (e.g., "length" from max-token
		// truncation) overrides the summary signal and triggers
		// retry. See TheoryOfSummaryCompletionRetry in summarize_incomplete.go.
		hasCompletion := len(generationSummaries) > 0
		isAbnormalFinish := isAbnormalFinishReason(finishReason)

		if hasCompletion && !isAbnormalFinish {
			break
		}
		// The first-attempt policy abandons the run instead of
		// summarizing the incomplete output and retrying it on the
		// same context. See TheoryOfFirstAttemptAbandonment.
		if ls.abortsOnFirstAttempt() {
			reason := "the response ended without the summary block"
			if isAbnormalFinish {
				reason = fmt.Sprintf("the response ended with abnormal finish reason %q", finishReason)
			}
			return generationResult{state: phaseState}, ls.abandonFirstAttempt(
				phaseState,
				attemptBase,
				reason,
				nil,
			)
		}
		if retry >= ls.maxRetries {
			break
		}

		// Record the truncation as an event node, immediately, and
		// record the truncated attempt's produced content as its own
		// nodes before the handoff request: the record keeps the
		// attempt's reasoning trace and body text, not only the
		// handoff's condensation of them. See TheoryOfLoopEvents and
		// TheoryOfSessionTree.
		truncatedDetail := "missing completion (no summary block)"
		if isAbnormalFinish {
			truncatedDetail = fmt.Sprintf("abnormal finish reason %q", finishReason)
		}
		ls.writeEventNode("truncated", fmt.Sprintf("attempt %d truncated (%d/%d): %s",
			ls.attempt, ls.attemptInGeneration, ls.maxRetries, truncatedDetail))
		ls.recordFailedAttemptTree(phaseState, attemptBase)

		// Output at or below the handoff threshold is retried verbatim
		// from the pre-request state: prefix caching makes the resend
		// cost only the output, so no feedback is appended (see
		// TheoryOfHandoff). Above the threshold the handoff condenses
		// the incomplete output and the retry feedback follows.
		// The measured output is the model's thoughts and body text
		// together with the output of the attempt's block processing,
		// which the retry discards. attemptBase is both the
		// incomplete-output window and the usage-injection window: the
		// injection sums this attempt's own last usage with the handoff
		// spend, never a prior attempt's. See
		// TheoryOfHandoffUsageAccounting.
		incompleteText := attemptOutputText(phaseState, attemptBase, prefetchedFutures)
		if !shouldHandoff(incompleteText) {
			ls.recordAttemptUsage(phaseState, attemptBase, "")
			if ls.opts.OnAttemptTruncated != nil {
				if rerr := ls.opts.OnAttemptTruncated(phaseState, ls.state, ""); rerr != nil {
					generationErr = rerr
					break
				}
			}
			continue
		}

		summary := ""
		retryPrompt := ""
		if ls.opts.Handoff != nil {
			// Record the handoff request's start immediately. See
			// TheoryOfLoopEvents.
			ls.writeEventNode("handoff-start", "handoff started for the incomplete output:\n\n"+incompleteText)
			handoff, rerr := ls.opts.Handoff(handoffInput(incompleteText, ls.sessionTree, ls.sessionParent()))
			if rerr == nil && handoff != nil {
				summary = handoff.Summary
				retryPrompt = handoff.Prompt
				// Record the produced handoff. See TheoryOfLoopEvents.
				ls.writeEventNode("handoff", handoffNodeContent(handoff))
				phaseState = appendHandoffUsage(phaseState, attemptBase, handoff.Usage)
			}
			ls.drainEventSink()
		}

		// Record the attempt's token usage, including the injected
		// handoff spend. See TheoryOfUsageLogging.
		ls.recordAttemptUsage(phaseState, attemptBase, "")

		// Record the truncated attempt in attempt statistics.
		// See TheoryOfAttemptStatistics.
		if ls.opts.OnAttemptTruncated != nil {
			if rerr := ls.opts.OnAttemptTruncated(phaseState, ls.state, summary); rerr != nil {
				generationErr = rerr
				break
			}
		}

		// Append the retry feedback. The feedback always names the
		// reason and the attempt number: an abnormal finish reason
		// frames the retry as truncation; any other missing-summary
		// attempt is a rule violation — the model ended its response
		// without the mandatory summary block — so the feedback says
		// so explicitly. Blocks from the failed attempt were
		// discarded, so the model must re-emit every block it intends
		// to take effect, together with the summary block. The
		// handoff prompt, when one was produced, follows the prefix.
		// See TheoryOfLoops and TheoryOfSummaryCompletionRetry.
		prefixTemplate := incompleteOutputHandoffPrefix
		if !isAbnormalFinish {
			prefixTemplate = missingSummaryRetryPrefix
		}
		retryParts := []generators.Part{
			generators.Text(fmt.Sprintf(prefixTemplate, retry+1, ls.maxRetries)),
		}
		retryParts = append(retryParts, ls.retryBlockCorrectionFeedback(generationParseErrors, collectedBlocks)...)
		if retryPrompt != "" {
			retryParts = append(retryParts, generators.Text(retryPrompt))
		}
		// The retry feedback is a round-triggering feedback: it ends
		// with the session tree outline. See TheoryOfSessionTree.
		retryParts = append(retryParts, treeOutlinePart(ls.sessionTree, ls.sessionParent()))
		var appendErr error
		ls.state, appendErr = ls.state.AppendContent(&generators.Content{
			Role:  generators.RoleUser,
			Parts: retryParts,
		})
		if appendErr != nil {
			break
		}
		// The retry feedback joins the session tree as an input node.
		// See TheoryOfSessionTree.
		ls.writeFeedbackInputNode(retryParts)

		// The retry attempt opens on the next loop iteration: its
		// attempt node and OnAttemptStart hook fire there,
		// keeping every attempt's opening bookkeeping in one place.
		// See TheoryOfLoopEvents.
	}

	if generationErr != nil {
		if ls.opts.OnPhaseError != nil {
			// The hook receives the attempt output — the model's
			// thoughts and body text together with the output of the
			// attempt's block processing — so a hook that condenses the
			// interrupted output into a handoff measures the same text
			// as the loop's own handoff decisions. See TheoryOfHandoff.
			phaseState = ls.opts.OnPhaseError(phaseState, generationErr,
				attemptOutputText(phaseState, attemptBase, prefetchedFutures))
		}
		// The failed attempt's produced content joins the tree as its
		// own nodes before the terminal error ends the run: every
		// failure path records the attempt's material, not only the
		// successful attempts'. The recording is idempotent, so an
		// attempt already recorded by its retry path is skipped. See
		// TheoryOfSessionTree.
		ls.recordFailedAttemptTree(phaseState, attemptBase)
		ls.recordAttemptUsage(phaseState, attemptBase, "error")
		return generationResult{state: phaseState}, generationErr
	}

	// When the retry budget is exhausted and the final attempt still
	// produced no summary block, synthesize a summary from the
	// generation's output and append it to the state as a summary
	// block. The synthesis applies to every exhausted generation whose
	// output exceeds the handoff threshold — including generations
	// whose blocks trigger components — because the summary block is
	// mandatory in every response: the attempt statistics and the
	// display front-end's Tree tab need the completion signal. The
	// measured output includes the attempt's block-processing output,
	// as every handoff decision does. See TheoryOfLoops and
	// TheoryOfHandoff.
	if len(generationSummaries) == 0 && ls.opts.Handoff != nil {
		incompleteText := attemptOutputText(phaseState, attemptBase, prefetchedFutures)
		if shouldHandoff(incompleteText) {
			// Record the handoff request's start immediately.
			// See TheoryOfLoopEvents.
			ls.writeEventNode("handoff-start", "handoff started for the incomplete output:\n\n"+incompleteText)
			if handoff, serr := ls.opts.Handoff(handoffInput(incompleteText, ls.sessionTree, ls.sessionParent())); serr == nil && handoff != nil {
				// Record the synthesized completion summary. See
				// TheoryOfLoopEvents.
				ls.writeEventNode("synthesized-summary", "synthesized completion summary:\n"+handoff.Summary)
				// Account the handoff request's own token spend so the
				// synthesized completion's attempt statistics and usage
				// line include it. The window starts at the final
				// attempt's base. See TheoryOfHandoffUsageAccounting.
				phaseState = appendHandoffUsage(phaseState, attemptBase, handoff.Usage)
				var appendErr error
				phaseState, appendErr = phaseState.AppendContent(&generators.Content{
					Role: generators.RoleLog,
					Parts: []generators.Part{
						generators.Text(FormatSummaryBlock(handoff.Summary)),
					},
				})
				if appendErr != nil {
					if ls.opts.OnPhaseError != nil {
						phaseState = ls.opts.OnPhaseError(phaseState, appendErr,
							attemptOutputText(phaseState, attemptBase, prefetchedFutures))
					}
					// The exhausted attempt's produced content joins
					// the tree before the error ends the run. See
					// TheoryOfSessionTree.
					ls.recordFailedAttemptTree(phaseState, attemptBase)
					ls.recordAttemptUsage(phaseState, attemptBase, "error")
					return generationResult{state: phaseState}, appendErr
				}
				generationSummaries = append(generationSummaries, handoff.Summary)
			}
			ls.drainEventSink()
		}
	}

	// OnAttemptSuccess hook.
	if ls.opts.OnAttemptSuccess != nil {
		if serr := ls.opts.OnAttemptSuccess(phaseState, generationSummaries); serr != nil {
			// A disk-change failure at flush time ends the run: the
			// snapshot diverged, so a retry cannot repair it. See
			// TheoryOfDiskChangeHandoff.
			var flushDiskChanged *changes.DiskChangedError
			if errors.As(serr, &flushDiskChanged) {
				return generationResult{state: phaseState}, ls.endOnDiskChange(serr, phaseState, attemptBase,
					ls.handoffOutputText(phaseState, attemptBase, prefetchedFutures))
			}
			// The hook's failure ends the run, but the attempt's
			// produced content joins the tree first: every failure
			// path records the attempt's material. The recording is
			// idempotent, so an attempt already recorded by its retry
			// path is skipped. See TheoryOfSessionTree.
			ls.recordFailedAttemptTree(phaseState, attemptBase)
			ls.recordAttemptUsage(phaseState, attemptBase, "error")
			return generationResult{state: phaseState}, serr
		}
	}

	// Record the attempt's token usage. See TheoryOfUsageLogging and
	// TheoryOfLoopEvents.
	ls.recordAttemptUsage(phaseState, attemptBase, "")

	// The successful attempt joins the session tree: the response
	// node, one summary node per summary body, and the block batch
	// (handled plus collected), whose nodes all hang under the
	// response node. A naming fault discards the block batch and is
	// fed back through the shared correction decision below. See
	// TheoryOfSessionTree.
	blockNodeNames := ls.recordAttemptTree(phaseState, attemptBase, generationSummaries, handledBlocks, collectedBlocks)

	ls.state = phaseState

	// Correction feedback: parse errors, unknown block kinds, and
	// session-tree naming errors are all unprocessable output — a
	// malformed block cannot be parsed, a well-formed block of an
	// unavailable kind cannot take effect, a mis-named block batch
	// cannot be recorded — so they share one decision and one
	// correction budget. Unknown kinds are computed from the
	// collected blocks; summary blocks were already extracted above,
	// so the summary kind never reaches the predicate. The naming
	// errors were stored by recordAttemptTree and are consumed here.
	// See TheoryOfUnknownBlockKinds and TheoryOfSessionTree.
	var unknownKinds []blocks.Block
	if ls.opts.KnownBlockKinds != nil {
		unknownKinds = unknownKindBlocks(collectedBlocks, ls.opts.KnownBlockKinds)
	}
	// The attempt's unprocessable output joins the tree as an error
	// node under the current response, regardless of the correction
	// budget: the node is the record; the budget governs only whether
	// the model is asked to correct. See TheoryOfSessionTree.
	ls.recordAttemptErrorNodes(generationParseErrors, unknownKinds)
	var correctionParts []generators.Part
	var generationUncorrected []*blocks.BlockParseError
	correctionParts, ls.parseErrorCorrections, ls.skipOnAttemptStart, generationUncorrected =
		decideBlockCorrectionFeedback(generationParseErrors, unknownKinds, ls.namingErrs, ls.parseErrorCorrections)
	ls.namingErrs = nil
	if len(generationUncorrected) > 0 {
		ls.uncorrectedParseErrors = appendUncorrectedParseErrors(ls.uncorrectedParseErrors, generationUncorrected)
	}

	// The first-attempt policy abandons the run instead of running a
	// correction round: a correction round re-sends the same large
	// context to repair a format fault, while a fresh loop produces a
	// conforming response instead. The unprocessable blocks stay in
	// the record: their error nodes were written above.
	// See TheoryOfFirstAttemptAbandonment.
	if len(correctionParts) > 0 && ls.abortsOnFirstAttempt() {
		return generationResult{state: phaseState}, ls.abandonFirstAttempt(
			phaseState,
			attemptBase,
			"the output carried blocks that need a correction round",
			nil,
		)
	}

	// No components: blocks are not processed between generations.
	// The correction feedback still continues the loop; otherwise the
	// run ends with the collected blocks.
	if len(ls.opts.Components) == 0 {
		if len(correctionParts) > 0 {
			feedbackParts := correctionParts
			// The feedback closes with the session tree outline, so
			// the model sees the session's structure. See
			// TheoryOfSessionTree.
			feedbackParts = append(feedbackParts, treeOutlinePart(ls.sessionTree, ls.sessionParent()))
			var aerr error
			ls.state, aerr = ls.state.AppendContent(&generators.Content{
				Role:  generators.RoleUser,
				Parts: feedbackParts,
			})
			if aerr != nil {
				return generationResult{state: ls.state}, aerr
			}
			ls.writeFeedbackInputNode(feedbackParts)
			ls.writeEventNode("continue", fmt.Sprintf("attempt %d continues: %s",
				ls.attempt,
				buildContinueReason(nil,
					len(generationParseErrors) > 0,
					len(unknownKinds) > 0)))
			return generationResult{
				state:        ls.state,
				summaries:    generationSummaries,
				continueNext: true,
			}, nil
		}
		return generationResult{
			state:       ls.state,
			summaries:   generationSummaries,
			finalBlocks: collectedBlocks,
		}, nil
	}

	// Process components. The prefetched futures travel with the
	// collected blocks, so each component consumes its blocks' own
	// outcomes in block order; the failed attempt's futures were
	// discarded with its blocks at the attempt reset. The session
	// tree is threaded through the tree-writing components, together
	// with the session parent that anchors the session's own nodes.
	// See components.TheoryOfReadOnlyPrefetch and
	// TheoryOfSessionTree.
	var generationRemaining []blocks.Block
	var combinedParts []generators.Part
	var outputs []components.ComponentOutput
	var treeOut *tree.Tree
	var triggered bool
	var cerr error
	generationRemaining, ls.state, combinedParts, outputs, treeOut, triggered, cerr = components.ProcessComponents(
		ls.ctx, ls.opts.Components, collectedBlocks, ls.state,
		ls.opts.Root, ls.opts.HTTPClient,
		ls.sessionTree, ls.sessionRoot,
		prefetchedFutures...,
	)
	if cerr != nil {
		return generationResult{state: ls.state}, cerr
	}
	ls.remainingBlocks = append(ls.remainingBlocks, generationRemaining...)

	// Block-result nodes attach to the block nodes written at the
	// attempt's success: one result child per block when the
	// component produced one part per block, a shared result node
	// otherwise. See TheoryOfSessionTree.
	ls.sessionTree = writeBlockResultNodes(treeOut, outputs, blockNodeNames)

	if len(correctionParts) > 0 {
		combinedParts = append(correctionParts, combinedParts...)
		triggered = true
	}

	if triggered {
		// The continue reason states why the next generation starts:
		// the kinds of blocks processed by components, the correction
		// feedback, or a component's state modification. A user-part
		// count is misleading here: a component that triggers through
		// a state modification alone (e.g., ingest appending fetched
		// content to the state) appends no parts, so the count reads
		// as 0. See TheoryOfLoops.
		matchedKinds := make(map[string]bool)
		for _, block := range collectedBlocks {
			matchedKinds[block.Kind] = true
		}
		for _, block := range generationRemaining {
			delete(matchedKinds, block.Kind)
		}
		var triggeredKinds []string
		for _, comp := range ls.opts.Components {
			if comp.Process != nil && matchedKinds[comp.Kind] {
				matchedKinds[comp.Kind] = false
				triggeredKinds = append(triggeredKinds, comp.Kind)
			}
		}
		continueReason := buildContinueReason(triggeredKinds,
			len(generationParseErrors) > 0,
			len(unknownKinds) > 0)
		// The feedback closes with the session tree outline, so the
		// model sees the session's structure. See
		// TheoryOfSessionTree.
		combinedParts = append(combinedParts, treeOutlinePart(ls.sessionTree, ls.sessionParent()))
		if len(combinedParts) > 0 {
			var aerr error
			ls.state, aerr = ls.state.AppendContent(&generators.Content{
				Role:  generators.RoleUser,
				Parts: combinedParts,
			})
			if aerr != nil {
				return generationResult{state: ls.state}, aerr
			}
			ls.writeFeedbackInputNode(combinedParts)
		}
		ls.writeEventNode("continue", fmt.Sprintf("attempt %d continues: %s",
			ls.attempt, continueReason))
		return generationResult{
			state:        ls.state,
			summaries:    generationSummaries,
			parts:        combinedParts,
			continueNext: true,
		}, nil
	}

	if ls.opts.OnIdle != nil {
		var idleContinue bool
		// The content count before the idle handler runs bounds the
		// user-input extraction: only the handler's delta is recorded
		// as the input node. See TheoryOfSessionTree.
		prevCount := generators.CountContents(ls.state)
		ls.state, idleContinue, cerr = ls.opts.OnIdle(ls.ctx, ls.state)
		if cerr != nil {
			return generationResult{state: ls.state}, cerr
		}
		if idleContinue {
			ls.recordIdleUserInput(ls.state, prevCount)
			ls.writeEventNode("idle", "idle input received; starting the next generation")
			return generationResult{
				state:        ls.state,
				summaries:    generationSummaries,
				continueNext: true,
			}, nil
		}
	}

	return generationResult{
		state:     ls.state,
		summaries: generationSummaries,
	}, nil
}

// drainEventSink records the generator-level events buffered in the
// scope's sink as session-tree event nodes of the same type, in
// occurrence order, and empties the sink. The events are written under
// the current attempt node, so an API error lands in the attempt it
// served. A nil sink drains nothing. See
// generators.TheoryOfEventRecorder.
func (ls *loopState) drainEventSink() {
	if ls.eventSink == nil || ls.sessionTree == nil {
		return
	}
	for _, event := range ls.eventSink.Drain() {
		ls.writeEventNode(tree.Type(event.Type), event.Detail)
	}
}

// describeGenerator renders the generator spec of one attempt as the
// generator node's content: the resolved spec path, the model
// identity, and the effective temperature, reasoning effort, and token
// limits. The spec path is the full resolved generator path (Spec.Name
// after resolveSpec, e.g. "google/flash"); specs constructed without
// resolution (built-in shortcuts, the ollama shorthand) carry no path
// and omit the field. The effective values mirror the generators'
// flag-over-spec precedence — the -temperature and -effort flags
// override the spec fields (see Gemini.Generate and
// OpenAI.Generate) — so the node's content reports the values the
// request actually carries, unlike the generators' "generating" log,
// which records the spec's effort even when the flag overrides it.
// Each token label names its config key so the rendered value is
// unambiguous: "max tokens" is MaxTokens (the context window),
// "max generate tokens" is MaxGenerateTokens, and "thinking tokens" is
// MaxThinkingTokens; see TheoryOfSpec. Max generate tokens come from
// the spec: every built-in command passes nil GenerateOptions, so the
// spec field is the effective limit; flags.MaxInitTokens bounds only
// the initial input budget and is not part of the request. Unset
// values are omitted from the detail. See TheoryOfLoopEvents.
func describeGenerator(
	spec generators.Spec,
	temperatureFlag generators.TemperatureFlag,
	effortFlag generators.EffortFlag,
) string {
	var parts []string
	if spec.Name != "" {
		parts = append(parts, fmt.Sprintf("spec %s", spec.Name))
	}
	parts = append(parts, fmt.Sprintf("model %s", spec.Model))
	if spec.Family != "" {
		parts = append(parts, fmt.Sprintf("family %s", spec.Family))
	}
	if temperatureFlag.Value != nil {
		parts = append(parts, fmt.Sprintf("temperature %g", *temperatureFlag.Value))
	} else if spec.Temperature != nil {
		parts = append(parts, fmt.Sprintf("temperature %g", *spec.Temperature))
	}
	if effortFlag != "" {
		parts = append(parts, fmt.Sprintf("effort %s", effortFlag))
	} else if spec.ReasoningEffort != "" {
		parts = append(parts, fmt.Sprintf("effort %s", spec.ReasoningEffort))
	}
	if spec.MaxGenerateTokens != nil {
		parts = append(parts, fmt.Sprintf("max generate tokens %d", *spec.MaxGenerateTokens))
	}
	if spec.MaxThinkingTokens != nil {
		parts = append(parts, fmt.Sprintf("thinking tokens %d", *spec.MaxThinkingTokens))
	}
	if spec.MaxTokens > 0 {
		parts = append(parts, fmt.Sprintf("max tokens %d", spec.MaxTokens))
	}
	return strings.Join(parts, ", ")
}

// recordAttemptUsage records the aggregated token usage of one attempt:
// as a usage event node in the session tree (the display source for a
// live consumer) and as a "usage" log entry. Attempts that record no
// token usage emit nothing. Measured usages append the speed fragment
// to the node's content; unmeasured usages leave it out. See
// TheoryOfUsageLogging and TheoryOfLoopEvents.
func (ls *loopState) recordAttemptUsage(state generators.State, attemptBaseCount int, outcome string) {
	// The usage is the last Usage part among the contents appended since
	// the attempt started, not a sum of streaming snapshots.
	// See TheoryOfUsageLogging.
	usage := extractLastUsage(state, attemptBaseCount)
	if usage.Prompt.TokenCount == 0 &&
		usage.Prompt.TokenCountCached == 0 &&
		usage.Candidates.TokenCount == 0 &&
		usage.Thoughts.TokenCount == 0 {
		return
	}
	outcomeSuffix := ""
	if outcome != "" {
		outcomeSuffix = " (" + outcome + ")"
	}
	// SpeedSuffix carries the measured ttft (streaming only) and average
	// speed when measured, staying empty for unmeasured usages.
	// See TheoryOfUsageTiming.
	ls.writeEventNode("usage", fmt.Sprintf("attempt %d usage%s: prompt %d, cached %d, completion %d, thoughts %d",
		ls.attempt, outcomeSuffix,
		usage.Prompt.TokenCount,
		usage.Prompt.TokenCountCached,
		usage.Candidates.TokenCount,
		usage.Thoughts.TokenCount,
	)+usage.SpeedSuffix())
	args := []any{
		"attempt", ls.attempt,
		"prompt", usage.Prompt.TokenCount,
		"cached", usage.Prompt.TokenCountCached,
		"completion", usage.Candidates.TokenCount,
		"thoughts", usage.Thoughts.TokenCount,
	}
	if outcome != "" {
		args = append([]any{"outcome", outcome}, args...)
	}
	// One-decimal string fields keep the fractional digit visible in the
	// text handler output; float values would print "30" instead of
	// "30.0". See TheoryOfUsageTiming.
	if usage.HasSpeed() {
		if usage.TimeToFirstToken > 0 {
			args = append(args,
				"ttft_seconds", fmt.Sprintf("%.1f", usage.TimeToFirstToken.Seconds()),
			)
		}
		args = append(args,
			"tokens_per_second", fmt.Sprintf("%.1f",
				float64(usage.GeneratedTokens())/usage.TotalDuration.Seconds()),
		)
	}
	ls.logger.InfoContext(ls.ctx, "usage", args...)
}

func (ls *loopState) endWithHandoff(err error, phaseState generators.State, attemptBase int, incompleteText string) *Handoff {
	// The terminated attempt's produced content joins the tree before
	// the handoff request is sent, so the record keeps the attempt's
	// thoughts and body text beside its handoff. See
	// TheoryOfSessionTree.
	ls.recordFailedAttemptTree(phaseState, attemptBase)
	// The first-attempt policy abandons the run instead of requesting a
	// handoff; the caller's error keeps the cause's type, so the next
	// loop still receives the recovery notice.
	// See TheoryOfFirstAttemptAbandonment.
	if ls.abortsOnFirstAttempt() {
		ls.writeEventNode("abandoned", fmt.Sprintf(
			"attempt %d abandoned by the first-attempt policy: the attempt failed while committing its changes", ls.attempt))
		ls.recordAttemptUsage(phaseState, attemptBase, "abandoned")
		return nil
	}
	var handoff *Handoff
	if ls.opts.Handoff != nil {
		// Only output above the handoff threshold warrants a handoff
		// request. The caller passes the attempt output — the model's
		// output together with the block-processing output. See
		// TheoryOfHandoff.
		if shouldHandoff(incompleteText) {
			ls.writeEventNode("handoff-start", "handoff started for the incomplete output:\n\n"+incompleteText)
			if h, herr := ls.opts.Handoff(handoffInput(incompleteText, ls.sessionTree, ls.sessionParent())); herr == nil && h != nil {
				handoff = h
				ls.writeEventNode("handoff", handoffNodeContent(h))
				phaseState = appendHandoffUsage(phaseState, attemptBase, h.Usage)
			}
			ls.drainEventSink()
		}
	}
	ls.recordAttemptUsage(phaseState, attemptBase, "error")
	return handoff
}

// endOnDiskChange terminates the run on a disk-change failure: it
// condenses the interrupted output into a handoff when one is
// available, records the failed attempt, and returns the terminal error
// the goal runner forwards to the next loop. The caller passes the
// attempt output the handoff decision measures. See
// TheoryOfDiskChangeHandoff.
func (ls *loopState) endOnDiskChange(err error, phaseState generators.State, attemptBase int, incompleteText string) *DiskChangeHandoffError {
	return &DiskChangeHandoffError{Err: err, Handoff: ls.endWithHandoff(err, phaseState, attemptBase, incompleteText)}
}

// finishWithError fills the result with the final state and yields the
// terminal error, ending the run. The caller must return immediately
// after the call. User-prompt inputs still queued join the session
// parent, keeping the record complete. The result's session tree is
// published only after the loop's last operation applied — the drained
// events and the terminal error node — so a continued run adopts every
// node this loop wrote and the next loop never writes a name this one
// already holds. See TheoryOfSessionTree and TheoryOfLoopEvents.
func (ls *loopState) finishWithError(err error, finalState generators.State) {
	ls.writePendingUserInputs(ls.sessionParent())
	ls.result.FinalState = finalState
	ls.result.RemainingBlocks = ls.remainingBlocks
	ls.result.UnprocessedBlocks = ls.unprocessedBlocks(ls.remainingBlocks)
	ls.result.ParseErrors = ls.uncorrectedParseErrors
	ls.runErr = err
	// The sink's remaining events (e.g., the failing request's API
	// error) join the tree before the terminal error node. See
	// generators.TheoryOfEventRecorder.
	ls.drainEventSink()
	// The terminal error joins the tree as a run-error event node
	// under the current attempt node before the final yield, so the
	// record carries it even when the consumer stops at the terminal
	// yield. See TheoryOfLoopEvents.
	if ls.sessionTree != nil {
		if next, _, werr := ls.sessionTree.WriteAuto(ls.attemptParent(), string(tree.TypeRunError), tree.TypeRunError, tree.AuthorProgram, "run error: "+err.Error()); werr == nil {
			ls.sessionTree = next
		}
	}
	// The result carries the run's final session tree so callers
	// outside the loop can extract subtree projections from it, and a
	// goal loop's runner adopts it as the run tree for the next loop.
	// It is published last, after every operation of the loop applied:
	// a tree published earlier hides the nodes written after it, and
	// the next loop's auto-named nodes collide with names it cannot
	// see. See TheoryOfSessionTree.
	ls.result.SessionTree = ls.sessionTree
	ls.emitTerminalTree(err)
}

// unprocessedBlocks returns the remaining blocks whose kinds the session
// cannot process. A nil predicate trusts every collected block, so it
// returns nil.
func (ls *loopState) unprocessedBlocks(remaining []blocks.Block) []blocks.Block {
	if ls.opts.KnownBlockKinds == nil {
		return nil
	}
	return unknownKindBlocks(remaining, ls.opts.KnownBlockKinds)
}

// finish fills the result with the final state and ends the run without
// an error. User-prompt inputs still queued — a feedback or idle input
// no attempt consumed because the run ended — join the session parent,
// keeping the record complete. See TheoryOfSessionTree.
func (ls *loopState) finish(finalState generators.State, finalBlocks []blocks.Block) {
	// The sink's remaining events join the tree before the run's nodes
	// close. See generators.TheoryOfEventRecorder.
	ls.drainEventSink()
	ls.writePendingUserInputs(ls.sessionParent())
	ls.result.FinalState = finalState
	ls.result.RemainingBlocks = finalBlocks
	ls.result.UnprocessedBlocks = ls.unprocessedBlocks(finalBlocks)
	ls.result.ParseErrors = ls.uncorrectedParseErrors
	// The result carries the run's final session tree so callers
	// outside the loop can extract subtree projections from it. See
	// TheoryOfSessionTree.
	ls.result.SessionTree = ls.sessionTree
}

// BlockHandler processes a block during streaming. If consumed is true,
// the block is not passed to ProcessComponents. If err is non-nil,
// streaming stops immediately. See TheoryOfLoops.
type BlockHandler func(block blocks.Block) (consumed bool, err error)

type RunOptions struct {
	// Generator is the model used for generation.
	Generator generators.Generator
	// InitialState is the starting state (without ParserState wrapping).
	// Run wraps it with ParserState internally.
	InitialState generators.State
	// StateDecorators wrap the state before the loop starts, in order.
	// Each decorator receives the state produced by the previous one.
	// The default is none; commands that need to observe state (e.g., the
	// TUI observing output content) pass their own implementations.
	// See StateDecorator.
	StateDecorators []StateDecorator
	// Components is the component set for block processing between
	// generations. When empty, no component processes blocks.
	// See Run.
	Components components.ComponentSet
	// BlockHandler processes blocks during streaming. May be nil.
	// If consumed is true, the block is not passed to ProcessComponents.
	BlockHandler BlockHandler
	// KnownBlockKinds reports whether a block kind is processable in
	// this session. When non-nil, the loop checks every collected block
	// — after summary extraction, so the summary kind never reaches the
	// predicate — and feeds back a correction error for each block whose
	// kind the predicate rejects, so a model emitting a kind the session
	// cannot process (an unknown or disabled kind) is corrected instead
	// of silently ignored; the feedback shares the parse-error
	// correction budget. When nil, no unknown-kind check happens and
	// collected blocks are trusted. Callers derive the predicate from
	// their ComponentSet via ComponentSet.KnownKinds, adding kinds
	// processed outside the component loop. See
	// TheoryOfUnknownBlockKinds.
	KnownBlockKinds func(kind string) bool
	// PhaseBuilder builds the phase chain for each generation.
	PhaseBuilder func(generators.Generator) generators.Phase
	// Root is the filesystem root for ProcessComponents. Optional.
	Root *os.Root
	// HTTPClient is the HTTP client for ProcessComponents. Optional.
	HTTPClient nets.HTTPClient
	// MaxGenerations limits the number of generations. 0 means
	// unlimited.
	MaxGenerations int

	// Command names the recording session when this run owns one — a
	// fresh run, which opens the session through the resolved recorder.
	// A continued run (a goal loop) leaves session ownership to the
	// runner, and the name is unused there. When empty, "codes" is
	// used. See records.TheoryOfInteractionRecording.
	Command string

	// OnAttemptStart is called before each attempt (including retries).
	// Used to reset per-attempt state (e.g., the attempt timer). The
	// file store is not reset here: generating from a state rolls the
	// file store bound to that state back to the state's version. See
	// changes.TheoryOfFileStoreBinding.
	OnAttemptStart func()

	// OnAttemptSuccess is called after a successful attempt, before
	// component processing. If it returns an error, the loop stops.
	// Used to flush per-attempt state (e.g., MemoryStore.Flush) and
	// collect attempt-level metadata (e.g., token statistics).
	// summaries contains summary block bodies extracted from the attempt.
	OnAttemptSuccess func(state generators.State, summaries []string) error

	// OnAttemptTruncated is called when an attempt is truncated (no
	// summary block or abnormal finish reason) and will be retried. It
	// receives the state with the truncated output, the state that will
	// be the base for the retry attempt, and the synthesized summary of
	// the truncated output. The callback records the truncated attempt
	// in attempt statistics. Unlike OnAttemptSuccess, it must not flush
	// per-attempt state (e.g., MemoryStore) because the truncated
	// attempt's changes are discarded. See TheoryOfLoops.
	OnAttemptTruncated func(truncatedState generators.State, retryBaseState generators.State, summary string) error

	// OnPhaseError is called when a phase returns an error, before
	// the loop stops. The returned state is included in the Result.
	// Used for error logging, tapping, or appending error content.
	// attemptOutput is the attempt output — the model's thoughts and
	// body text together with the output of the attempt's block
	// processing — so a hook that condenses the interrupted output into
	// a handoff measures the same text as the loop's own handoff
	// decisions. See TheoryOfHandoff.
	OnPhaseError func(state generators.State, err error, attemptOutput string) generators.State

	// RetryOnMissingCompletion enables retry when no summary block is
	// found in the collected blocks after an attempt, or when the finish
	// reason indicates abnormal termination (e.g., "length" from
	// max-token truncation). The summary block is the mandatory
	// completion signal — no other block kind (ingest, shell, continue,
	// go-test, go-src) replaces or implies it — so every attempt missing
	// a summary block is retried, including attempts whose blocks
	// trigger components. See TheoryOfSummaryCompletionRetry in
	// summarize_incomplete.go.
	RetryOnMissingCompletion bool
	// RetryOnError enables retry when any error occurs after the model
	// has output content during an attempt. Output above the handoff
	// threshold is summarized (using Handoff if available) and the error
	// context and the summary are appended as user content; output at or
	// below the threshold retries verbatim from the pre-generation state
	// with nothing appended. Either way the retry discards the attempt's
	// pending changes: generating from the retry state rolls the file
	// store bound to that state back to the state's version (see
	// changes.TheoryOfFileStoreBinding). Errors
	// that occur before any content is output do not trigger retry. See
	// TheoryOfLoops and TheoryOfHandoff.
	RetryOnError bool
	// MaxRetries limits retries per generation when
	// RetryOnMissingCompletion or RetryOnError is true. Defaults to 3
	// when either is true and MaxRetries is 0.
	MaxRetries int
	// AbortOnFirstAttemptFailure abandons the run when its FIRST attempt
	// needs recovery — a truncated or abnormal response without the
	// summary block, an error after content was produced, or
	// unprocessable blocks that would need a correction round — instead
	// of recovering it: no handoff request is sent, no retry attempt
	// runs, no correction round follows, and the in-memory changes of an
	// uncommitted attempt are never flushed. The run ends at once; its
	// error carries the cause's own terminal type when one exists — a
	// disk change keeps DiskChangeHandoffError, an exceeded context
	// window keeps ContextExceededError — so the caller applies that
	// cause's own feedback and counting rule, and it is
	// FirstAttemptAbandonedError otherwise. Either way the caller starts
	// the next loop with a fresh context. Attempts after the first keep
	// the ordinary recovery paths. See TheoryOfFirstAttemptAbandonment.
	AbortOnFirstAttemptFailure bool
	// Handoff summarizes incomplete output into a self-contained handoff
	// before retrying. If output is below the threshold or handoff is nil,
	// retry proceeds directly.
	Handoff func(incompleteText string) (*Handoff, error)

	// OnIdle is called when no component triggers after a generation. It
	// allows the caller to provide interactive input (e.g., chat prompt)
	// and decide whether to continue with another generation. If OnIdle
	// returns continue=true, a new generation starts. If false or OnIdle
	// is nil, the loop ends. OnIdle is only invoked when Components is
	// non-empty. See TheoryOfIdleHandler.
	OnIdle IdleHandler
}

// knownKindsPhaseBuilder configures the streaming ParserState with the
// session's known block kinds before the first phase appends model output.
// runGeneration passes an exact *blocks.ParserState to the first phase;
// AppendContent and Flush preserve the predicate in all later states.
func knownKindsPhaseBuilder(builder func(generators.Generator) generators.Phase, known func(string) bool) func(generators.Generator) generators.Phase {
	if builder == nil || known == nil {
		return builder
	}
	return func(generator generators.Generator) generators.Phase {
		phase := builder(generator)
		if phase == nil {
			return nil
		}
		return func(ctx context.Context, state generators.State) (generators.Phase, generators.State, error) {
			if parser, ok := state.(*blocks.ParserState); ok {
				state = parser.WithKnownKinds(known)
			}
			return phase(ctx, state)
		}
	}
}

// formatHandoffPrompt formats the retry user prompt with the handoff content.
// See TheoryOfHandoff.
func formatHandoffPrompt(retryPrompt string, attempt, maxAttempts int) string {
	return fmt.Sprintf(incompleteOutputHandoffPrefix, attempt, maxAttempts) + retryPrompt
}

// handoffNodeContent renders the handoff event node's content: the
// parsed summary, the handoff request's raw output, and its reasoning.
// The request runs outside the loop's state chain, so this node is the
// only path for its raw material into the record. See TheoryOfHandoff.
func handoffNodeContent(h *Handoff) string {
	var b strings.Builder
	b.WriteString("handoff summary:\n")
	b.WriteString(h.Summary)
	if h.RawOutput != "" {
		b.WriteString("\n\nhandoff response:\n")
		b.WriteString(h.RawOutput)
	}
	for _, thought := range h.Thoughts {
		b.WriteString("\n\nhandoff reasoning:\n")
		b.WriteString(thought)
	}
	return b.String()
}

// Result holds the outcome of a generation loop.
type Result struct {
	// FinalState is the state after the last generation (without
	// ParserState).
	FinalState generators.State
	// RemainingBlocks are blocks not matched by any component.
	RemainingBlocks []blocks.Block
	// UnprocessedBlocks is the subset of RemainingBlocks whose kinds the
	// session's KnownBlockKinds predicate rejects. Known kinds left for
	// delivery outside the component loop, such as dry-run change blocks,
	// are not failures. Like RemainingBlocks, this list accumulates across
	// generations, so goal mode requires a fresh clean result before
	// accepting done.
	UnprocessedBlocks []blocks.Block
	// ParseErrors lists blocks that could not be parsed and were not
	// corrected within the maxParseErrorCorrections correction budget.
	// In unattended operation, callers (e.g., the goal runner) can
	// inspect this to detect silent change loss from persistently
	// malformed model output. See TheoryOfLoops.
	ParseErrors []*blocks.BlockParseError
	// SessionTree is the run's final session tree: every operation of the
	// run — inputs, responses, summaries, blocks, results, errors, —
	// is a node, and callers outside the loop extract subtree projections
	// from it. See TheoryOfSessionTree.
	SessionTree *tree.Tree
	// Diffs are the session diffs of all changes applied through the
	// in-memory file store during this run. The goal runner carries
	// them in the next loop's feedback so a verification loop sees what
	// the previous loop changed (see goalReviewDiffPrompt).
	Diffs []changes.FileDiff
}

const TheoryOfRunDecorators = `
Run decorator theory:
- A RunDecorator wraps one Run value: it observes the run's tree
  iterator or transforms its options, never replacing the loop.
  RunDecorators is one dscope-provided list; the default is empty, so a
  scope without a display front-end runs undecorated.
- Module.Run applies the decorators inside its provider, in list order,
  after the run binds its SessionTreeContinuation. The application
  point is load-bearing: a display front-end that shadows the Run
  definition with a static wrapper resolved before the goal loop forks
  its continuation freezes the continuation at the zero value — every
  loop opens a fresh tree and the display shows only the current loop.
  A decorator travels with the scope instead: each loop scope
  re-evaluates Module.Run, re-binds that loop's continuation, and
  applies the decorator, so one run owns one tree and the display sees
  every loop's nodes.
`

// RunDecorator wraps one Run value, observing the run or transforming
// its options. See TheoryOfRunDecorators.
type RunDecorator func(Run) Run

// RunDecorators is the dscope-provided list of Run decorators applied
// by Module.Run inside its provider. See TheoryOfRunDecorators.
type RunDecorators []RunDecorator

// RunDecorators provides the default: no decorators. A display
// front-end forks this provider with its decorator. See
// TheoryOfRunDecorators.
func (Module) RunDecorators() RunDecorators {
	return nil
}

// Run provider: the generation loop with the session bookkeeping bound
// at provider resolution — the interaction recorder and the generator
// event sink are dscope provided, so a run resolved in a command's
// scope records into that scope's recorder and drains that scope's
// sink. A fresh run owns its recording session: the recorder's sink is
// attached to the run's tree before the first write and the session
// ends with the run's terminal error. A continued run — a goal loop —
// receives the runner's session tree and leaves session ownership to
// the runner, which attached the sink and opened the session. A fresh
// run records the run's task decision as a decision::task node under
// the session root: the judgment runs during prompt assembly in the
// same scope, so the decision's material waits in the scope's
// TaskDecisionSink until the tree opens. See TheoryOfTaskDecision.
// The scope's GoalLoop enables the first-attempt abandonment policy: a
// positive loop number means this run is one goal loop, whose first
// attempt runs on the largest context the loop assembles, so an attempt
// that needs recovery is abandoned instead of recovered and the next
// loop retries from scratch. See TheoryOfFirstAttemptAbandonment.
// See records.TheoryOfInteractionRecording and TheoryOfGoalMode.
func (Module) Run(
	recorder *records.Recorder,
	eventSink *generators.EventSink,
	logger logs.Logger,
	temperatureFlag generators.TemperatureFlag,
	effortFlag generators.EffortFlag,
	continuation SessionTreeContinuation,
	goalLoop GoalLoop,
	decorators RunDecorators,
	treeSink *gotools.TreeEventSink,
	decisionSink *TaskDecisionSink,
) Run {
	run := Run(func(ctx context.Context, opts RunOptions, result *Result) iter.Seq2[*tree.Tree, error] {
		if result == nil {
			result = &Result{}
		}
		// The streaming parser uses the same kind membership test as
		// unknown-kind correction, so a malformed opening for a known
		// kind produces feedback instead of disappearing into prose.
		opts.PhaseBuilder = knownKindsPhaseBuilder(opts.PhaseBuilder, opts.KnownBlockKinds)
		// The first-attempt policy belongs to goal loops: the scope's
		// GoalLoop is positive inside a goal loop and zero otherwise,
		// so an attended session keeps the ordinary recovery paths.
		// See TheoryOfFirstAttemptAbandonment.
		if goalLoop > 0 {
			opts.AbortOnFirstAttemptFailure = true
		}
		return func(yield func(*tree.Tree, error) bool) {
			// The loop state carries the mutable state of the run. Every
			// event write yields the full session tree through the
			// guarded emitTree/emitTerminalTree methods. The temperature
			// and effort flag values feed the request event node's
			// content; they are dscope provided, captured here like the
			// logger. See TheoryOfLoopEvents.
			ls := &loopState{
				ctx:             ctx,
				opts:            opts,
				result:          result,
				yield:           yield,
				state:           opts.InitialState,
				maxRetries:      opts.MaxRetries,
				logger:          logger,
				temperatureFlag: temperatureFlag,
				effortFlag:      effortFlag,
				recorder:        recorder,
				eventSink:       eventSink,
			}
			if ls.maxRetries == 0 && (opts.RetryOnMissingCompletion || opts.RetryOnError) {
				ls.maxRetries = defaultMaxRetries
			}

			// One run, one tree: a fresh Run builds the tree under the
			// tree's root; a continued Run — a goal loop — receives the
			// run's tree and the loop node the goal runner prepared, and
			// writes every session node of the loop under that node. The
			// session's system node joins under the session root either
			// way; the initial user input joins the first attempt node.
			// See TheoryOfSessionTree and TheoryOfGoalMode.
			if continuation.Tree != nil {
				ls.sessionTree = continuation.Tree
				ls.sessionRoot = continuation.Parent
				// The attempt counter continues across the goal's loops:
				// the goal's one tree already carries every earlier loop's
				// attempt nodes, so the loop resumes the sequence instead
				// of restarting at 1 under its own loop node. See
				// TheoryOfSessionTree.
				ls.attempt = len(ls.sessionTree.ByType(tree.TypeAttempt))
			} else {
				ls.sessionTree = tree.New()
				ls.sessionRoot = "root"
				// A fresh run owns its recording session: the recorder's
				// sink is attached to the run's tree before the first
				// write, so every operation of the run is one session's
				// operation stream, and the session ends with the run's
				// terminal error. A continued run leaves session ownership
				// to the runner, which attached the sink and opened the
				// session before the loop. See
				// records.TheoryOfInteractionRecording and
				// TheoryOfGoalMode.
				if recorder != nil && recorder.Enabled() {
					ls.sessionTree = ls.sessionTree.WithOpSink(recorder.Sink())
					command := opts.Command
					if command == "" {
						command = "codes"
					}
					recorder.StartSession(command)
					defer func() {
						recorder.EndSession(ls.runErr)
					}()
				}
				// The run's task decision joins the tree as a
				// decision::task node under the session root: the
				// decision selected whether the codes base prompt
				// enters the system prompt, so it opens the session's
				// record. The judgment runs during prompt assembly,
				// before this tree opens, so its material waited in
				// the scope's decision sink. A goal run's decision is
				// written by the runner under the run tree's root
				// instead, because the judgment is made once per run;
				// a continued run's sink is fresh and empty, because
				// its scope carries the judged value as a fork. See
				// TheoryOfTaskDecision.
				ls.sessionTree = writeTaskDecisionNode(ls.sessionTree, ls.sessionRoot, decisionSink.Drain())
			}
			ls.sessionTree = writeInitialSystemNode(ls.sessionTree, ls.sessionRoot, opts.InitialState)
			// gotools' context-assembly diagnostics — the token
			// composition summaries recorded during PartsProvider.Parts
			// and SimplifyFiles — are buffered in the per-scope
			// TreeEventSink, because context assembly runs before the
			// session tree opens. Drain them here, before the first
			// yield, and replay each record as a context event node
			// under the session root, so the display's event projection
			// shows what the context assembly decided. The sink is
			// dscope-provided and fresh per Reset, so each goal loop
			// drains only its own assembly. See TheoryOfLoopEvents and
			// gotools.TheoryOfTokenComposition.
			for _, detail := range treeSink.Drain() {
				ls.writeEventNode("context", detail)
			}
			// The initial user input is the first queued user prompt: it
			// joins the first attempt node when the attempt opens. See
			// TheoryOfSessionTree.
			if text := initialUserText(opts.InitialState); text != "" {
				ls.pendingUserInputs = append(ls.pendingUserInputs, pendingUserInput{author: tree.AuthorUser, content: text})
			}
			// The initial tree — the system node under the session root —
			// is yielded before the first generation, so a consumer
			// renders the session from its first pull. See
			// TheoryOfLoopEvents.
			ls.emitTree()

			// Apply the state decorators after the recording session is
			// established so decorations (e.g., observing output content
			// for a TUI) see every subsequent content append. Decorators
			// are applied in order, each wrapping the state produced by
			// the previous one. See StateDecorator.
			for _, decorator := range opts.StateDecorators {
				if decorator != nil {
					ls.state = decorator(ls.state)
				}
			}

			// The main loop: each iteration is one generation. A
			// generation produces a summary and parts; when parts exist,
			// the next generation starts. The generation's occurrences
			// are recorded as event nodes and the full tree is yielded by
			// runGeneration through the guarded yield; usage recording
			// lives inside runGeneration, scoped to each attempt. See
			// TheoryOfLoops and TheoryOfLoopEvents.
			for generation := 1; opts.MaxGenerations == 0 || generation <= opts.MaxGenerations; generation++ {
				outcome, err := ls.runGeneration()
				if err != nil {
					ls.finishWithError(err, outcome.state)
					return
				}
				if outcome.continueNext {
					continue
				}
				if outcome.finalBlocks != nil {
					ls.finish(outcome.state, outcome.finalBlocks)
				} else {
					ls.finish(ls.state, ls.remainingBlocks)
				}
				return
			}
			ls.finish(ls.state, ls.remainingBlocks)
		}
	})
	// Decorators wrap the loop after it binds the per-run continuation:
	// each loop scope's re-evaluation of this provider re-binds that
	// loop's SessionTreeContinuation and re-applies the decorators, so a
	// display front-end's decorator observes every continued run. See
	// TheoryOfRunDecorators.
	for _, decorator := range decorators {
		if decorator != nil {
			run = decorator(run)
		}
	}
	return run
}

// ExtractIncompleteOutput collects Text and Thought parts from contents
// appended after prevCount, returning them as a single string. It is
// the model-output half of attemptOutputText, which adds the attempt's
// block-processing output for the loop's handoff decisions. See
// TheoryOfHandoff.
func ExtractIncompleteOutput(state generators.State, prevCount int) string {
	var parts []string
	i := 0
	for c := range state.Contents() {
		if i < prevCount {
			i++
			continue
		}
		for _, p := range c.Parts {
			switch p := p.(type) {
			case generators.Text:
				parts = append(parts, string(p))
			case generators.Thought:
				parts = append(parts, string(p))
			}
		}
		i++
	}
	return strings.Join(parts, "\n")
}

// extractFinishReason scans new contents (after prevCount) for FinishReason
// parts and returns the last finish reason found. Used to detect abnormal
// termination such as max-token truncation ("length"). See
// TheoryOfSummaryCompletionRetry in generate.go.
func extractFinishReason(state generators.State, prevCount int) string {
	var reason string
	i := 0
	for c := range state.Contents() {
		if i >= prevCount {
			for _, p := range c.Parts {
				if fr, ok := p.(generators.FinishReason); ok {
					reason = string(fr)
				}
			}
		}
		i++
	}
	return reason
}

// abnormalFinishReasons lists finish reasons that indicate the output was
// truncated or ended abnormally, warranting a retry with content
// summarization. "length" (OpenAI) and "max_tokens" (some providers) mean the
// model hit the output token limit. The comparison is case-insensitive.
var abnormalFinishReasons = map[string]bool{
	"length":     true,
	"max_tokens": true,
}

// isAbnormalFinishReason reports whether the finish reason indicates
// the output was truncated or otherwise ended abnormally, warranting a
// retry with content summarization. See TheoryOfSummaryCompletionRetry in
// generate.go.
func isAbnormalFinishReason(reason string) bool {
	return abnormalFinishReasons[strings.ToLower(reason)]
}

// formatParseErrors formats collected parse errors as user content fed
// back to the model for self-correction. The message states that only the
// listed blocks were not applied and must be re-emitted, so the model does
// not re-emit already-applied blocks (which would duplicate
// ADD_BEFORE/ADD_AFTER changes). The attempt number makes the correction
// budget explicit so the model knows when it is on its final attempt and
// that persistently malformed blocks will be silently dropped. The full
// error text — block kind, delimiter, collision hints, and partial
// content — gives the model a concrete target for correction. After the
// correction, the model must resume the original task: the correction
// round is part of the same work, and ending after the fix would strand
// the remaining plan in a fresh goal loop with no other context. See
// TheoryOfParseErrorCollection and TheoryOfLoops.
func formatParseErrors(errors []*blocks.BlockParseError, attempt, maxAttempts int) string {
	var sb strings.Builder
	sb.WriteString("[System note: The following blocks in your previous output could not be parsed and were not applied. Re-emit ONLY the corrected versions of these blocks. Do NOT re-emit any other blocks — they were applied successfully and re-emitting them would duplicate changes. ")
	fmt.Fprintf(&sb, "This is correction attempt %d of %d; if the corrected blocks remain malformed after the final attempt, they will be silently dropped. ", attempt, maxAttempts)
	sb.WriteString("After re-emitting the corrected blocks, CONTINUE the original task exactly where it stopped before the malformed blocks: the correction is not the completion of the task. Then end your response with a summary block.]\n\n")
	for _, parseErr := range errors {
		sb.WriteString(parseErr.Error())
		sb.WriteString("\n\n")
	}
	return sb.String()
}

// formatDiscardedAttemptParseErrors formats parse errors for a retry that
// discards the whole attempt. Unlike an ordinary correction round, the
// retry requires every intended block to be re-emitted, so this message
// does not claim that the other blocks were applied successfully.
func formatDiscardedAttemptParseErrors(errors []*blocks.BlockParseError, attempt, maxAttempts int) string {
	var sb strings.Builder
	sb.WriteString("[System note: The following blocks in your previous output could not be parsed. The whole attempt was discarded, so re-emit every block you intend to take effect, including corrected versions of these blocks. ")
	fmt.Fprintf(&sb, "This is correction attempt %d of %d; if the corrected blocks remain malformed after the final attempt, they will be silently dropped. ", attempt, maxAttempts)
	sb.WriteString("After re-emitting the required blocks, CONTINUE the original task exactly where it stopped: the correction is not the completion of the task. Then end your response with a summary block.]\n\n")
	for _, parseErr := range errors {
		sb.WriteString(parseErr.Error())
		sb.WriteString("\n\n")
	}
	return sb.String()
}

// appendUncorrectedParseErrors appends parse errors to the accumulated
// uncorrected list, skipping errors already recorded from previous
// generations. A model that fails to correct tends to repeat the same
// malformed block; deduplication keeps Result.ParseErrors concise.
func appendUncorrectedParseErrors(
	accumulated []*blocks.BlockParseError,
	generationErrors []*blocks.BlockParseError,
) []*blocks.BlockParseError {
	for _, parseErr := range generationErrors {
		duplicate := false
		for _, existing := range accumulated {
			if existing.Boundary == parseErr.Boundary &&
				existing.BlockKind == parseErr.BlockKind &&
				existing.Content == parseErr.Content {
				duplicate = true
				break
			}
		}
		if !duplicate {
			accumulated = append(accumulated, parseErr)
		}
	}
	return accumulated
}
