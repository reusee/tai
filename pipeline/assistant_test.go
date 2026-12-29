package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/components"
	"github.com/reusee/tai/flags"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/pipeline/codetypes"
	"github.com/reusee/tai/records"
)

// assistantMockGenerator records the state of the single request it
// receives and answers with one thought part and one text part.
type assistantMockGenerator struct {
	systemPrompt string
	userText     string
	calls        int
}

func (g *assistantMockGenerator) Spec() generators.Spec {
	return generators.Spec{Name: "assistant-mock"}
}

func (g *assistantMockGenerator) CountTokens(text string) (int, error) {
	return len(text), nil
}

func (g *assistantMockGenerator) Generate(
	ctx context.Context,
	state generators.State,
	options *generators.GenerateOptions,
) (generators.State, error) {
	g.calls++
	g.systemPrompt = state.SystemPrompt()
	for content := range state.Contents() {
		for _, part := range content.Parts {
			if text, ok := part.(generators.Text); ok {
				g.userText += string(text)
			}
		}
	}
	next, err := state.AppendContent(&generators.Content{
		Role: generators.RoleModel,
		Parts: []generators.Part{
			generators.Thought("internal reasoning"),
			generators.Text("the assistant answer"),
		},
	})
	if err != nil {
		return nil, err
	}
	return next, nil
}

// TestAssistantComponent verifies the assistant component: the block body
// reaches the assistant model as the user prompt of a single-message state
// with no system prompt, the response's text — thoughts excluded — returns
// as the block's part, and an over-limit body is fed back without reaching
// the model. See TheoryOfAssistantBlocks.
func TestAssistantComponent(t *testing.T) {
	mock := &assistantMockGenerator{}
	comp := NewAssistantComponent(func() (generators.Generator, error) {
		return mock, nil
	})

	result := comp.Process(context.Background(), &components.ProcessContext{
		Blocks: []blocks.Block{{
			Kind: "assistant",
			Body: "what is the latest stable Go version?",
		}},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if mock.calls != 1 {
		t.Fatalf("expected one assistant request, got %d", mock.calls)
	}
	if mock.systemPrompt != "" {
		t.Fatalf("expected an empty system prompt, got %q", mock.systemPrompt)
	}
	if mock.userText != "what is the latest stable Go version?" {
		t.Fatalf("the block body did not reach the assistant as the user prompt: %q", mock.userText)
	}
	if len(result.Parts) != 1 {
		t.Fatalf("expected one part, got %d", len(result.Parts))
	}
	text := string(result.Parts[0].(generators.Text))
	if !strings.Contains(text, "the assistant answer") {
		t.Fatalf("the response text is missing: %q", text)
	}
	if strings.Contains(text, "internal reasoning") {
		t.Fatalf("thoughts leaked into the response: %q", text)
	}

	// An over-limit body is fed back and never reaches the model.
	result = comp.Process(context.Background(), &components.ProcessContext{
		Blocks: []blocks.Block{{
			Kind: "assistant",
			Body: strings.Repeat("字", maxAssistantRequestRunes+1),
		}},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if mock.calls != 1 {
		t.Fatalf("an over-limit request must not reach the model, calls: %d", mock.calls)
	}
	if text := string(result.Parts[0].(generators.Text)); !strings.Contains(text, "1024") {
		t.Fatalf("expected the rune-limit fault, got %q", text)
	}
}

// TestAssistantComponentGating verifies the configuration gate: the
// assistant component joins the codes component set only when an assistant
// model is configured, so an unset model keeps the kind and its prompt out
// of the system prompt entirely. See TheoryOfAssistantBlocks.
func TestAssistantComponentGating(t *testing.T) {
	newScope := func() dscope.Scope {
		return dscope.New(
			modes.ForTest(t),
			new(Module),
		).Fork(
			func() codetypes.PartsProvider { return mockPartsProvider{} },
			func() records.QueryRecord {
				return func(query records.RecordQuery) (*records.RecordQueryResult, error) {
					return &records.RecordQueryResult{Query: query}, nil
				}
			},
			func() GetAssistantGenerator {
				return func() (generators.Generator, error) { return nil, nil }
			},
		)
	}

	find := func(comps CodesComponents) *components.Component {
		for i := range comps.ComponentSet {
			if comps.ComponentSet[i].Kind == "assistant" {
				return &comps.ComponentSet[i]
			}
		}
		return nil
	}

	withModel := newScope().Fork(
		func() flags.AssistantModel { return "helper" },
	).Get[CodesComponents]()
	comp := find(withModel)
	if comp == nil {
		t.Fatal("a configured assistant model must add the assistant component")
	}
	if !strings.Contains(comp.PromptSection, "Assistant Block Kind") {
		t.Fatalf("the assistant prompt section is missing: %q", comp.PromptSection)
	}

	withoutModel := newScope().Get[CodesComponents]()
	if find(withoutModel) != nil {
		t.Fatal("an unset assistant model must keep the assistant component out")
	}
	if strings.Contains(withoutModel.PromptSections(), "Assistant Block Kind") {
		t.Fatal("an unset assistant model must keep the assistant prompt out of the system prompt")
	}
}

// TestAssistantPromptSelfContained verifies the prompt's central rule:
// the assistant model sees only the block body, so the body must carry
// the context the answer depends on. See TheoryOfAssistantBlocks.
func TestAssistantPromptSelfContained(t *testing.T) {
	prompt := AssistantBlockSystemPrompt
	for _, want := range []string{
		"sees only the block body",
		"has no access to this conversation",
		"self-contained body",
		"the answer depends on",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("AssistantBlockSystemPrompt must include %q", want)
		}
	}
}

// TestAssistantPromptListsScenarios verifies the prompt carries the
// consultative scenario guide and the implementation boundary. See
// TheoryOfAssistantBlocks.
func TestAssistantPromptListsScenarios(t *testing.T) {
	prompt := AssistantBlockSystemPrompt
	for _, want := range []string{
		"never for concrete implementation work",
		"Emit an assistant block for these consultative scenarios",
		"Do not emit an assistant block for",
		"second opinion",
		"security audit",
		"Concrete implementation work",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("AssistantBlockSystemPrompt must include %q", want)
		}
	}
}
