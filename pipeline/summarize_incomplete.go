package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/logs"
)

const TheoryOfHandoff = `
When a generation attempt is truncated (no summary block) or errors after
producing partial output, a handoff summary is constructed before retrying.
Truncation often occurs because the model attempted too many changes at
once, exceeding output length limits. HandoffSystemPrompt is itself the
theory text for what the handoff must carry — the preserved thinking, the
atomicity acknowledgment, and the task-partitioning guidance — and it is
not repeated here.

The handoff threshold governs when a handoff runs at all. Only output
that exceeds the threshold is condensed into a handoff. Every handoff
decision — the loop's retry decisions, its synthesized completion
summary, its terminal disk-change and context-exceeded handoffs, and the
phase-error hook that condenses a terminal error — measures the attempt
output: the model's thoughts and body text together
with the output of the attempt's block processing, the prefetched
results, so a small model response whose blocks produced a large output
still earns a handoff instead of a verbatim retry that wastes that work.
The measured text is the material the handoff request receives. Prefix
caching makes a verbatim resend of the pre-request state cost only the
output, so discarding small output and retrying it unchanged is cheaper
than generating a handoff. Output at or below the threshold is retried
directly from the state sent with the failed request, with no feedback,
error message, or handoff prompt appended.

All changes are atomic: a truncated or failed attempt applies nothing to
disk, so there is no completed work on disk and claims that changes took
effect are hallucinations. The handoff is therefore transient error
recovery, not history: it is injected into one retry request and never
persists as compressed context (see TheoryOfContextPhilosophy).

The handoff model selection rule is owned by TheoryOfHandoffModel and is
not repeated here. The handoff prompt instructs the model to wrap the
concise handoff summary in a boundary-delimited block with kind "handoff".
The system parses the block body as the handoff content; if the model does
not emit a valid handoff block (missing, malformed, or unclosed), the
response is treated as empty and retried, preventing incorrect or
incomplete content from being used as handoff instructions. Handoff
generation retries without an attempt limit on failure or missing block;
the loop exits only when a valid handoff block is produced or the context
is cancelled. Cancellation is logged and the caller retries with empty
handoff content, so the run continues rather than aborting. The bounded
caller is goal mode: a goal loop's handoff abandons after three
consecutive failed attempts — a generation error or a response without a
valid block — and the returned error is fatal for the run, so the goal
runner abandons the loop and carries the error into the next loop as
corrective feedback (see TheoryOfGoalMode). Three consecutive failures
indicate severe model failure; unbounded retries would burn the loop's
budget on a hopeless generation, while attended sessions keep the
unbounded policy.

A goal loop's first attempt never reaches the handoff path: the
first-attempt abandonment policy ends the loop before any handoff request
is sent (see TheoryOfFirstAttemptAbandonment), so the bounded policy above
governs the loop's later attempts, which run on a context that already
produced conforming output.

The handoff request runs outside the loop's state chain, so it joins the
session tree from the outside: the loop writes a handoff-start event node
carrying the incomplete output immediately before the handoff request is
sent, and a handoff node carrying the produced summary, the request's raw
output, and its reasoning thoughts after it is produced. A live consumer
therefore sees the request in progress rather than waiting for its
result, and the record keeps the handoff's own material. The nodes carry
the attempt attribution but no retry-budget figures: handoff generation's
retry policy is not the generation attempt budget (unbounded in attended
sessions, bounded only in goal mode), so a budget display such as
"attempt x/y" would misrepresent it. The captured handoff text is read
from an inner buffer that excludes thoughts, so the returned summary
contains only the model's final text. The failed attempt's own thoughts
and body text join the tree beside the handoff nodes, recorded before the
handoff request is sent, so the record keeps what the interrupted attempt
had already generated.

The fixed instructional prompt (HandoffSystemPrompt) is placed in the
system prompt; the user content carries only the dynamic incomplete
output.
`

// TheoryOfHandoffUsageAccounting explains how the handoff request's own
// token usage reaches attempt statistics; the constant body carries the
// mechanism and its boundaries. See also TheoryOfAttemptStatistics and
// TheoryOfUsageLogging.
const TheoryOfHandoffUsageAccounting = `Handoff usage accounting: the handoff summarizer runs on throwaway
per-attempt states, so its Usage parts never reach the collectors,
which scan only the main generation state. The spend travels with the
delivered Handoff value, accumulated across all generating attempts,
and the loop injects one RoleLog usage content before the attempt's
statistics are recorded, carrying the failed attempt's own last usage
plus the handoff usage. The injection window starts at the attempt's
pre-generation base (attemptBase), so a prior attempt's usage —
retained in the state on error retries — is never re-attributed, and
the retry base predates the injection, so the next attempt never
rescans it; last-Usage collection and RoleLog invisibility to the model
keep the accounting exact. Only a produced Handoff accounts usage: a
handoff failing on every attempt leaves its spend outside the
statistics.`

// Handoff holds the outcome of summarizing interrupted or truncated output
// for a self-contained handoff to the next generation. See TheoryOfHandoff.
type Handoff struct {
	// Summary is the summary of the truncated output: the handoff event
	// node's content and the retry attempt's summary in attempt
	// statistics.
	Summary string
	// Prompt is the self-contained summary fed to the retry attempt as
	// user input.
	Prompt string
	// Usage is the token usage of the handoff generation itself, summed
	// across all of its attempts. Callers inject it into the generation
	// state so attempt statistics include the handoff's spend.
	// See TheoryOfHandoffUsageAccounting.
	Usage generators.Usage
	// RawOutput is the handoff request's final text output, the text the
	// summary was parsed from. The handoff request runs outside the
	// loop's state chain, so the loop writes this into the handoff event
	// node to keep the raw material of the handoff in the record.
	// See TheoryOfHandoff.
	RawOutput string
	// Thoughts is the handoff request's reasoning, accumulated across
	// its generating attempts. It is the only path for that reasoning
	// into the session tree. See TheoryOfHandoff.
	Thoughts []string
}

// HandoffStateDecorator wraps the handoff generation's state before
// generation starts. The default provider is nil, in which case the
// handoff output is not displayed. A display front-end (e.g., tai's
// TUI) forks this type to observe the handoff request's contents, so
// every part reaches the display carrying its role and thinking state
// and part boundaries are preserved. See TheoryOfHandoff.
type HandoffStateDecorator func(generators.State) generators.State

func (Module) HandoffStateDecorator() HandoffStateDecorator {
	return nil
}

// HandoffObserver reports the lifecycle of a handoff generation request.
// HandoffStart is called before the first attempt and HandoffEnd after
// the last attempt (success or failure). A display front-end (e.g., tai's
// TUI) implements this interface to reflect the handoff state in its
// output tab title. See TheoryOfHandoff.
type HandoffObserver interface {
	HandoffStart()
	HandoffEnd()
}

func (Module) HandoffObserver() HandoffObserver {
	return nil
}

// minHandoffLength is the minimum byte size of produced content —
// thoughts and body text together with the output of the attempt's
// block processing — that warrants a handoff summary. Prefix caching
// makes a verbatim retry from the pre-request state cost only the
// output, so a handoff is worth its extra generation cost only when
// discarding larger output would cost more. Content at or below the
// threshold is retried verbatim with no feedback appended.
// See TheoryOfHandoff.
const minHandoffLength = 8 << 10

// shouldHandoff reports whether the produced content exceeds the
// handoff threshold. Every handoff decision passes the attempt output:
// the model's thoughts and body text together with the output of the
// attempt's block processing. See TheoryOfHandoff.
func shouldHandoff(content string) bool {
	return len(content) > minHandoffLength
}

// maxHandoffConsecutiveFailures is the goal-mode bound on the handoff
// retry loop: after this many consecutive failed attempts — a generation
// error or a response without a valid handoff block — the handoff is
// abandoned with an error that is fatal for the run, so the goal runner
// abandons the loop and carries the error into the next loop as
// corrective feedback. Non-goal sessions pass a zero bound and keep the
// retries unbounded. See TheoryOfHandoff and TheoryOfGoalMode.
const maxHandoffConsecutiveFailures = 3

const HandoffSystemPrompt = `You are a handoff assistant. The previous model generation was interrupted or truncated before completion. Truncation often happens because too many changes were attempted at once, exceeding the model's output limit. Because changes are applied atomically, nothing in the interrupted output was applied to disk: the attempt's output was discarded and nothing was completed, so there is no completed work on disk. Claims that changes took effect are hallucinations — the output process failed, so nothing took effect.

Your task is to extract the valuable thinking from the interrupted output — discoveries, insights, analysis, decisions, and attempted code modifications — and condense them into a concise, self-contained handoff that guides the next generation round to partition its work effectively.

CRITICAL CONSTRAINTS:
- Do NOT assume the next generation round can see the previous truncated output or its reasoning. The previous raw output is DISCARDED and will NOT appear in conversation history. Your handoff notes are the ONLY information passed forward.
- Everything necessary to continue must be SELF-CONTAINED in your summary.
- Acknowledge that changes were not applied to disk (atomic rollback), but identify what code changes were attempted or generated so the next round knows what modifications were underway.
- Guide task partitioning: if the previous round was truncated due to output volume or attempting too many changes, explicitly identify what changes were attempted, evaluate whether they are sound, and advise the next round to complete an initial manageable subset of those changes first and use a continue block to partition the remaining work across subsequent rounds, rather than repeatedly emitting an oversized response that triggers truncation again. Also advise the next round to batch independent work into the same round — parallel context fetches, unrelated commands, unrelated change blocks — so the partitioned work needs fewer rounds.
- The handoff is reference material, not a substitute for thinking: the next round must still think for itself, reason about the problem, and apply its own judgment. State established insights and conclusions clearly so the model does not repeat lengthy preliminary analysis or re-derive conclusions.

Prioritize:
- Important discoveries and insights established about the codebase or problem
- Key decisions and conclusions about the problem and approach
- Specific code modifications and change blocks that were being produced or attempted
- Guidance on task partitioning: which changes to complete first in the upcoming round and how to use continue blocks for remaining work to avoid output truncation

BLOCK FORMAT REQUIREMENT (CRITICAL):
- Wrap the handoff summary in a boundary-delimited block. The block kind is "handoff": a bare kind written immediately after the delimiter in the opening header line, with no colon and no query. The kind is a scheme, never a query parameter.
- The opening header line consists of exactly two words: your chosen two-character delimiter, then the word handoff.
- The block body must contain ONLY the handoff summary text.
- Do not output any prose before or after the block.
- If you fail to emit a valid, properly closed handoff block, the system will treat the response as empty and retry, so ensure the block is well-formed with a matched opening marker and closing line.`

// fullHandoffSystemPrompt combines the handoff-specific instructions with the
// unified block format prompt so the model knows both what to produce (a
// handoff block) and how to format it (the heredoc-delimited block format).
// The block format prompt is appended after the handoff instructions so the
// handoff guidance stays in the stable prefix and the format rules follow.
// See TheoryOfHandoff.
func fullHandoffSystemPrompt() string {
	return HandoffSystemPrompt + "\n\n" + blocks.BlockFormatSystemPrompt
}

// parseHandoffBlock extracts the body of a handoff block from the model's
// output. It parses the boundary-delimited blocks and returns the first
// block whose kind is "handoff". If no valid handoff block is found —
// either because the model did not emit a block, the block was malformed
// or unclosed, or the body is empty — the function returns false, and
// the caller treats the response as empty, triggering a retry. This
// prevents using incorrect or incomplete handoff content as if it were
// valid, which would feed wrong instructions to the next generation.
// See TheoryOfHandoff.
func parseHandoffBlock(text string) (string, bool) {
	parsedBlocks, err := blocks.ParseBlocks([]byte(text))
	if err != nil {
		return "", false
	}
	for _, block := range parsedBlocks {
		if block.Kind == "handoff" {
			body := strings.TrimSpace(block.Body)
			if body != "" {
				return body, true
			}
		}
	}
	return "", false
}

// createHandoff is the unexported package-level implementation behind the
// CreateHandoff dscope function type: it summarizes truncated or failed
// generation output into a self-contained handoff carried into the next
// generation. The implementation stays a plain function so tests can call
// it directly. This is the default, unbounded form; goal mode uses the
// bounded general form createHandoffWithBound. See TheoryOfHandoff and
// TheoryOfDscopeBoundFunctions.
func createHandoff(
	ctx context.Context,
	logger logs.Logger,
	handoffGenerators []generators.Generator,
	incompleteText string,
	decorator HandoffStateDecorator,
	observer HandoffObserver,
) (*Handoff, error) {
	return createHandoffWithBound(ctx, logger, handoffGenerators, incompleteText, decorator, observer, 0)
}

func createHandoffWithBound(
	ctx context.Context,
	logger logs.Logger,
	handoffGenerators []generators.Generator,
	incompleteText string,
	decorator HandoffStateDecorator,
	observer HandoffObserver,
	maxConsecutiveFailures int,
) (*Handoff, error) {
	if !shouldHandoff(incompleteText) {
		return nil, nil
	}

	// An empty handoff generator list cannot produce a summary; return
	// nil so the caller retries without handoff content rather than
	// panicking on a modulo-by-zero. In normal operation the provider
	// always resolves at least one generator (the default model), so this
	// guards only direct calls with an empty slice (e.g., tests).
	if len(handoffGenerators) == 0 {
		return nil, nil
	}

	if observer != nil {
		observer.HandoffStart()
		defer observer.HandoffEnd()
	}

	var lastErr error
	// totalUsage accumulates the token usage of every generating attempt,
	// including attempts whose response lacked a valid handoff block, so
	// the delivered Handoff reports the full spend of producing it.
	// See TheoryOfHandoffUsageAccounting.
	var totalUsage generators.Usage
	// handoffThoughts accumulates the reasoning of every generating
	// attempt: the handoff runs outside the loop's state chain, so the
	// delivered Handoff is the only path for that reasoning into the
	// session tree. See TheoryOfHandoff.
	var handoffThoughts []string
	// attempts counts the started attempts; after the loop it is the
	// completed-attempt count reported by the abort log.
	attempts := 0
	// failures counts consecutive failed attempts: a generation error or
	// a response without a valid handoff block. It feeds the bound check.
	failures := 0

	// handoffExhausted reports the abandonment when the bound is reached.
	// The returned error becomes the run's terminal error and the next
	// goal loop's corrective feedback, so its message states the attempt
	// count and wraps the last failure cause. See TheoryOfHandoff.
	handoffExhausted := func(failures int) error {
		err := fmt.Errorf(
			"handoff generation failed after %d consecutive attempts: %w",
			failures, lastErr,
		)
		logger.ErrorContext(ctx, "handoff abandoned: consecutive-failure bound reached",
			"attempts", failures,
			"bound", maxConsecutiveFailures,
			"err", err,
		)
		return err
	}

	// The loop exits when a valid handoff block is produced, the context
	// is cancelled, or — with a positive bound — the consecutive-failure
	// count reaches maxConsecutiveFailures. See TheoryOfHandoff.
	for ctx.Err() == nil {
		attempt := attempts
		attempts++

		// The handoff model is a single model; the generator slice has
		// one element. The modulo is retained for safety but always
		// resolves to index 0.
		generator := handoffGenerators[attempt%len(handoffGenerators)]

		outputText, thoughts, attemptUsage, err := runHandoffAttempt(ctx, generator, incompleteText, decorator)
		if err != nil {
			lastErr = err
			failures++
			logger.WarnContext(ctx, "handoff incomplete output: generation failed",
				"attempt", attempt+1,
				"model", generator.Spec().Model,
				"err", err,
			)
			if maxConsecutiveFailures > 0 && failures >= maxConsecutiveFailures {
				return nil, handoffExhausted(failures)
			}
			continue
		}
		handoffThoughts = append(handoffThoughts, thoughts...)
		totalUsage.Prompt.TokenCount += attemptUsage.Prompt.TokenCount
		totalUsage.Prompt.TokenCountCached += attemptUsage.Prompt.TokenCountCached
		totalUsage.Candidates.TokenCount += attemptUsage.Candidates.TokenCount
		totalUsage.Thoughts.TokenCount += attemptUsage.Thoughts.TokenCount

		// Parse the handoff block from the model's output. The model is
		// instructed to wrap the handoff summary in a boundary-delimited
		// block with kind "handoff". If no valid block is found (missing,
		// malformed, or unclosed), the response is treated as empty and
		// retried, preventing incorrect or incomplete content from being
		// used as handoff instructions. See TheoryOfHandoff.
		handoffText, ok := parseHandoffBlock(outputText)
		if ok {
			return &Handoff{
				Summary:   handoffText,
				Prompt:    handoffText,
				Usage:     totalUsage,
				RawOutput: outputText,
				Thoughts:  handoffThoughts,
			}, nil
		}
		lastErr = fmt.Errorf("no valid handoff block found in response")
		failures++
		logger.WarnContext(ctx, "handoff incomplete output: no valid handoff block found",
			"attempt", attempt+1,
			"model", generator.Spec().Model,
		)
		if maxConsecutiveFailures > 0 && failures >= maxConsecutiveFailures {
			return nil, handoffExhausted(failures)
		}
	}
	if lastErr != nil {
		err := fmt.Errorf("handoff incomplete output aborted after %d attempts: %w", attempts, lastErr)
		logger.ErrorContext(ctx, "handoff incomplete output aborted",
			"attempts", attempts,
			"err", err,
		)
	}
	// A cancelled handoff is not fatal: the caller retries with empty
	// handoff content, so the run continues rather than aborting. The
	// cancellation is logged above for visibility. See TheoryOfHandoff.
	return nil, nil
}

func runHandoffAttempt(
	ctx context.Context,
	generator generators.Generator,
	incompleteText string,
	decorator HandoffStateDecorator,
) (string, []string, generators.Usage, error) {
	var state generators.State
	state = generators.NewPrompts(fullHandoffSystemPrompt(), []*generators.Content{
		{
			Role: generators.RoleUser,
			Parts: []generators.Part{
				generators.Text(incompleteText),
			},
		},
	})
	var buf bytes.Buffer
	state = generators.NewOutput(state, &buf, false)
	// The decorator observes the state chain so a display front-end
	// receives every appended part with its role and thinking state,
	// instead of a byte stream that loses part boundaries. See
	// TheoryOfHandoff.
	if decorator != nil {
		state = decorator(state)
	}
	newState, err := generator.Generate(ctx, state, &generators.GenerateOptions{})
	if err != nil {
		return "", nil, generators.Usage{}, err
	}
	// The attempt's final usage is read from the throwaway state so the
	// spend can travel with the delivered Handoff. See
	// TheoryOfHandoffUsageAccounting.
	return buf.String(), extractModelThoughts(newState), extractLastUsage(newState, 0), nil
}

// extractModelThoughts collects the Thought parts of the model contents
// produced by one summarize attempt. The Output capture buffer excludes
// thoughts (showThoughts=false), so the recorded response needs them
// appended separately; when a response fails to parse, the thoughts are
// often the only signal of what the model actually produced.
// See TheoryOfHandoff.
func extractModelThoughts(state generators.State) []string {
	if state == nil {
		return nil
	}
	var thoughts []string
	for content := range state.Contents() {
		if content.Role != generators.RoleModel && content.Role != generators.RoleAssistant {
			continue
		}
		for _, part := range content.Parts {
			if thought, ok := part.(generators.Thought); ok && len(thought) > 0 {
				thoughts = append(thoughts, string(thought))
			}
		}
	}
	return thoughts
}

// extractLastUsage returns the last Usage part found in the state's
// contents at or after sinceContentCount, or the zero value when none
// exists. Generators append the final usage of a generation as a Usage
// part, so scanning the generated state yields the spend of that
// generation. Used to carry the handoff attempt's usage out of its
// throwaway state and to verify the injected sums in tests. See
// TheoryOfHandoffUsageAccounting.
func extractLastUsage(state generators.State, sinceContentCount int) generators.Usage {
	if state == nil {
		return generators.Usage{}
	}
	var usage generators.Usage
	i := 0
	for c := range state.Contents() {
		if i >= sinceContentCount {
			for _, p := range c.Parts {
				if u, ok := p.(generators.Usage); ok {
					usage = u
				}
			}
		}
		i++
	}
	return usage
}

// appendHandoffUsage appends one RoleLog content carrying the attempt's
// token usage including the handoff request's spend: the last usage
// already recorded since sinceContentCount (the generating attempt's
// final usage) plus handoffUsage, accumulated across the handoff's
// attempts. The statistics collectors take the last Usage part of the
// scanned window, so the sum becomes the attempt's accounted usage;
// RoleLog content is filtered out of API message assembly, so the
// injection is invisible to the model. States are immutable and the
// retry base predates the injection, so the following attempt's scan
// window never double counts it. An append failure skips the
// injection: usage accounting is best effort and must not fail the
// recovery path. A fully zero sum adds no information and is skipped,
// so an empty handoff usage cannot shadow a real one with zeros.
// See TheoryOfHandoffUsageAccounting.
func appendHandoffUsage(
	state generators.State,
	sinceContentCount int,
	handoffUsage generators.Usage,
) generators.State {
	total := extractLastUsage(state, sinceContentCount)
	total.Prompt.TokenCount += handoffUsage.Prompt.TokenCount
	total.Prompt.TokenCountCached += handoffUsage.Prompt.TokenCountCached
	total.Candidates.TokenCount += handoffUsage.Candidates.TokenCount
	total.Thoughts.TokenCount += handoffUsage.Thoughts.TokenCount
	if total.Prompt.TokenCount == 0 &&
		total.Prompt.TokenCountCached == 0 &&
		total.Candidates.TokenCount == 0 &&
		total.Thoughts.TokenCount == 0 {
		return state
	}
	newState, err := state.AppendContent(&generators.Content{
		Role:  generators.RoleLog,
		Parts: []generators.Part{total},
	})
	if err != nil {
		return state
	}
	return newState
}

// FormatSummaryBlock wraps a summary in a boundary-delimited summary
// block with a fresh delimiter, so a synthesized summary carries the
// same completion-signal shape as a model-emitted summary block.
func FormatSummaryBlock(summary string) string {
	delimiter := freshDelimiter()
	return "《" + delimiter + " summary\n" + summary + "\n" + delimiter
}

// freshDelimiter returns a fresh pair of uncommon Chinese characters for
// use as a block delimiter in system-generated blocks. The delimiter is
// chosen randomly from a set of uncommon Chinese characters so it is
// unlikely to appear in the block body.
func freshDelimiter() string {
	const uncommonChars = "龘靐齉爩麤黿鼍爨灪虋齾齑靁齌齍齎齏爞齔齕"
	chars := []rune(uncommonChars)
	return string([]rune{
		chars[rand.IntN(len(chars))],
		chars[rand.IntN(len(chars))],
	})
}
