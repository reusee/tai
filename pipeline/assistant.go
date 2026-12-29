package pipeline

import (
	"context"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/flags"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/nets"
)

const TheoryOfAssistantBlocks = `
The assistant block lets the session's model ask a one-shot question to a
second, assistant model, so a small main model can borrow knowledge and
judgment it lacks. The use is consultative — knowledge, design judgment,
diagnosis, review — never concrete implementation, which stays with the main
model. Each block is one independent request, not a conversation: the body
goes to the assistant as the user prompt of a fresh single-message state
with no system prompt, and the response's text parts — thoughts excluded —
return as user content for the next generation. The assistant model sees
only the body, not the session's conversation, files, or other blocks, so
the body is self-contained: it carries the question and the context the
answer depends on. The body is capped at a
small rune limit because the assistant model is typically expensive; an
empty body, an over-limit body, and a failed request are fed back as text
parts, so the model corrects the block without a failed round. The
component joins a set only when an assistant model is configured
(flags.AssistantModel): an unset model leaves the kind, its prompt section,
and its processing out of the session entirely. The request modifies
nothing, so the component declares a per-block Compute and the generation
loop prefetches it at parse time. See
components.TheoryOfReadOnlyPrefetch.
`

// maxAssistantRequestRunes caps the assistant request content, because
// the assistant model is typically expensive.
const maxAssistantRequestRunes = 1024

// AssistantBlockSystemPrompt teaches the assistant block kind: the block
// body is one self-contained one-shot request to the assistant model,
// which sees no other context, the response arrives in the next round
// without thinking content, and the summary-first stop discipline every
// stop-and-wait kind follows. See TheoryOfAssistantBlocks and
// blocks.TheoryOfSummaryBlocks.
const AssistantBlockSystemPrompt = `
Assistant Block Kind:

Use the "assistant" kind to ask a one-shot question to the assistant model. The assistant model is a second model that complements the session's model with knowledge and judgment the main model lacks. Use it for consultative work and never for concrete implementation work. The block body is the request; the opening header carries no query parameter.

**Emit an assistant block for these consultative scenarios:**
- Obscure protocol, language, or runtime details: RFC rules, undefined behavior, version-specific quirks.
- Domain knowledge outside general programming: cryptography, codecs, finance precision rules, kernel mechanisms.
- The idiomatic usage or known pitfalls of a large third-party library or framework.
- A comparison of candidate designs — data structures, concurrency models, caching strategies — under stated constraints, with a recommendation.
- A review of a public API contract, module boundary, or error model before the implementation starts.
- A risk assessment of a breaking change, such as a schema migration or a state machine refactor, with a rollback plan.
- A second opinion after two or three failed fix attempts: send the symptom, a minimal reproduction, and the error.
- Static reasoning about a deadlock, race condition, memory leak, or distributed consistency anomaly.
- An algorithm design, complexity analysis, or performance optimization for a dynamic programming, graph, or spatial indexing problem.
- An enumeration of edge cases for a state machine, permission matrix, regular expression, or SQL query.
- A security audit of sensitive code: authentication, encryption, SQL concatenation, deserialization, command execution.

**Do not emit an assistant block for:**
- Concrete implementation work: writing routine code, boilerplate, batch renames, formatting, or generating diffs. Implement these directly.
- Facts that a local command, compiler, linter, or test verifies directly.
- Trivial work with no ambiguity.
- Open-ended requirements that need several clarification rounds.

**Semantics:**
- Each block is one independent request, not a conversation: the body is sent as the user prompt of a single-message state with no system prompt. The assistant model sees only the block body: it has no access to this conversation, the system prompt, the files, the session tree, or any other block.
- Write a self-contained body: state the question and include every fact, definition, constraint, code excerpt, and error message the answer depends on. Copy into the body any material from the session that the answer relies on.
- The body is limited to 1024 runes, because the assistant model is typically expensive. Spend the budget on the question and the context the answer depends on; when the needed context exceeds the budget, condense it to the essentials or ask a narrower question.
- The response's text — without the assistant's thinking content — arrives as user content at the start of the NEXT round.
- An empty body, an over-limit body, or a failed request is fed back as a text part in the next round; correct the block and emit it again.

**Rules:**
- Decide by the scenarios above whether the task needs this kind; no pattern requires it.
- Assistant responses are NOT available in the current response: they arrive as user content at the start of the NEXT round.
- Do NOT emit change blocks whose content depends on an assistant response: the response has not arrived yet.
- After the last assistant block's closing line, emit the summary block IMMEDIATELY, then end the response and wait for the response.
- Never end a response on an assistant block, and never stop at its closing line: stopping there omits the mandatory summary block, the response is treated as incomplete, and it is discarded and retried — its blocks are discarded, so the request never runs unless it is re-emitted with the summary.
- The assistant block is NOT a completion signal. MUST still emit a summary block in the same round, after the assistant block. Every round must end with a summary block.
`

// GetAssistantGenerator resolves the configured assistant model. An empty
// AssistantModel yields a nil generator without an error, so callers gate
// the feature on the configuration. A configured but unresolvable model
// fails with an error that names the selection. See
// TheoryOfAssistantBlocks.
type GetAssistantGenerator func() (generators.Generator, error)

func (Module) GetAssistantGenerator(
	assistantModel flags.AssistantModel,
	getGenerator generators.GetGenerator,
) GetAssistantGenerator {
	return func() (generators.Generator, error) {
		if assistantModel == "" {
			return nil, nil
		}
		generator, err := getGenerator(string(assistantModel))
		if err != nil {
			return nil, fmt.Errorf("assistant model %q (set by the -assistant-model flag or the assistant_model config path): %w", assistantModel, err)
		}
		return generator, nil
	}
}

// NewAssistantComponent returns the assistant block component: the model
// asks one-shot questions to the configured assistant model, one request
// per block, and the response text — thoughts excluded — is fed back as
// user content for the next generation. The request modifies nothing, so
// the component declares a per-block Compute and the generation loop
// prefetches it at parse time; its Process consumes the prefetched
// outcomes in block order. A malformed block or a failed request is fed
// back as a text part, so the model corrects the block in the next round.
// See TheoryOfAssistantBlocks and
// components.TheoryOfReadOnlyPrefetch.
func NewAssistantComponent(getAssistantGenerator GetAssistantGenerator) components.Component {
	computeOne := func(
		ctx context.Context,
		block blocks.Block,
		root *os.Root,
		httpClient nets.HTTPClient,
	) ([]generators.Part, error) {
		return computeAssistantBlock(ctx, block, getAssistantGenerator)
	}
	return components.Component{
		Kind:          "assistant",
		PromptSection: AssistantBlockSystemPrompt,
		Compute:       computeOne,
		Process: func(ctx context.Context, pctx *components.ProcessContext) components.ProcessResult {
			parts, err := components.ConsumePrefetchedBlockParts(ctx, pctx,
				func(ctx context.Context, block blocks.Block) ([]generators.Part, error) {
					return computeAssistantBlock(ctx, block, getAssistantGenerator)
				})
			return components.ProcessResult{Parts: parts, Err: err}
		},
	}
}

// computeAssistantBlock computes the user-content parts of one assistant
// block: the body becomes the user prompt of a single-message state with
// no system prompt, the assistant model generates once, and the response
// text — thoughts excluded — is rendered for the model. An empty body, an
// over-limit body, and a failed request yield text parts rather than
// errors, so the model corrects the block in the next round. The
// per-block shape is what makes the request prefetchable at parse time.
// See TheoryOfAssistantBlocks.
func computeAssistantBlock(
	ctx context.Context,
	block blocks.Block,
	getAssistantGenerator GetAssistantGenerator,
) ([]generators.Part, error) {
	if strings.TrimSpace(block.Body) == "" {
		return []generators.Part{generators.Text(
			"[assistant: the block body was empty; put the request in the block body.]\n\n")}, nil
	}
	if n := utf8.RuneCountInString(block.Body); n > maxAssistantRequestRunes {
		return []generators.Part{generators.Text(fmt.Sprintf(
			"[assistant: the request is %d runes; the limit is %d. Shorten the request and emit the block again.]\n\n",
			n, maxAssistantRequestRunes))}, nil
	}
	generator, err := getAssistantGenerator()
	if err != nil {
		return []generators.Part{generators.Text(fmt.Sprintf(
			"[assistant: %v]\n\n", err))}, nil
	}
	if generator == nil {
		return []generators.Part{generators.Text(
			"[assistant: no assistant model is configured.]\n\n")}, nil
	}
	var state generators.State
	state = generators.NewPrompts("", []*generators.Content{
		{
			Role: generators.RoleUser,
			Parts: []generators.Part{
				generators.Text(block.Body),
			},
		},
	})
	baseCount := generators.CountContents(state)
	decided, err := generator.Generate(ctx, state, nil)
	if err != nil {
		return []generators.Part{generators.Text(fmt.Sprintf(
			"[assistant: %v]\n\n", err))}, nil
	}
	response := assistantResponseText(decided, baseCount)
	return []generators.Part{generators.Text(
		"[Assistant response]\n\n" + response + "\n\n")}, nil
}

// assistantResponseText joins the text parts of the contents the
// generation appended after the request; thought parts are skipped, so
// the model receives the answer without the assistant's reasoning. See
// TheoryOfAssistantBlocks.
func assistantResponseText(state generators.State, sinceCount int) string {
	var texts []string
	count := 0
	for content := range state.Contents() {
		count++
		if count <= sinceCount {
			continue
		}
		for _, part := range content.Parts {
			if text, ok := part.(generators.Text); ok {
				texts = append(texts, string(text))
			}
		}
	}
	return strings.Join(texts, "")
}
