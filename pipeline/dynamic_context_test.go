package pipeline

import (
	"strings"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/gotools"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/pipeline/codetypes"
)

type mockPartsProvider struct{}

var _ codetypes.PartsProvider = mockPartsProvider{}

func (mockPartsProvider) Parts(int, func(string) (int, error), []string) ([]generators.Part, error) {
	return nil, nil
}

func TestSystemPromptDynamicContext(t *testing.T) {
	// Dynamic context is always enabled: the ingest section is an
	// unconditional part of the codes system prompt.
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	if !strings.Contains(string(prompt), "Ingest Block Kind") {
		t.Fatal("system prompt must include ingest block section")
	}
}

func TestSystemPromptIngestBlockNotCompletionSignal(t *testing.T) {
	// Mirrors TestSystemPromptGoSrcBlock: the assembled codes system prompt
	// must teach that an ingest block does not replace the summary block, so
	// the stop-and-wait instruction never licenses omitting the round's
	// summary block. See blocks.TheoryOfIngestBlocks and
	// blocks.TheoryOfSummaryBlocks.
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	s := string(prompt)
	if !strings.Contains(s, "ingest block is NOT a completion signal") {
		t.Fatal("system prompt must state that ingest block is not a completion signal and summary is still required")
	}
}

func TestSystemPromptReadOnlyFiles(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	if !strings.Contains(string(prompt), "Read-Only Files") {
		t.Fatal("system prompt must include the read-only files section")
	}
	if !strings.Contains(string(prompt), "read-only") {
		t.Fatal("system prompt must reference read-only files")
	}
}

func TestSystemPromptSkeletonFiles(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	if !strings.Contains(string(prompt), "Skeleton Files") {
		t.Fatal("system prompt must include the skeleton files section")
	}
	if !strings.Contains(string(prompt), "begin of skeleton of file") {
		t.Fatal("system prompt must reference the skeleton marker")
	}
	if !strings.Contains(string(prompt), "ingest block") {
		t.Fatal("system prompt must instruct fetching originals with ingest blocks")
	}
}

func TestSystemPromptGoExtraSystemPrompt(t *testing.T) {
	// go.extra_system_prompt enters only Go sessions: the codes pipeline
	// gates the Go-specific prompts on the session's parts provider being
	// gotools.PartsProvider, so the any_text default command (a non-Go
	// project) never carries them.
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return gotools.PartsProvider{} },
		func() gotools.ExtraSystemPrompt {
			return gotools.ExtraSystemPrompt{"go-specific system prompt"}
		},
	).Get[SystemPrompt]()
	if !strings.Contains(string(prompt), "go-specific system prompt") {
		t.Fatal("go session must include go.extra_system_prompt content")
	}

	prompt = dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
		func() gotools.ExtraSystemPrompt {
			return gotools.ExtraSystemPrompt{"go-specific system prompt"}
		},
	).Get[SystemPrompt]()
	if strings.Contains(string(prompt), "go-specific system prompt") {
		t.Fatal("non-go session must not include go.extra_system_prompt content")
	}
}

func TestSystemPromptContinueBlock(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	s := string(prompt)
	if !strings.Contains(s, "Continue Block Kind") {
		t.Fatal("system prompt must teach continue blocks in every codes session: continue blocks remain the model's way of prompting the next round's user input")
	}
	if strings.Contains(s, "continue blocks are not accepted in this session") {
		t.Fatal("system prompt must not announce continue blocks as unavailable: the continue mechanism is retained")
	}
}

func TestSystemPromptSummaryBlock(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	if !strings.Contains(string(prompt), "Summary Block Kind") {
		t.Fatal("system prompt must include summary block section")
	}
	if !strings.Contains(string(prompt), "bullet list") {
		t.Fatal("system prompt must describe the summary body as a bullet list")
	}
}

func TestSystemPromptNoTheoryConstantReferences(t *testing.T) {
	// System prompts are model-facing text, and a theory constant's source
	// may never reach the model's context, so a prompt reference such as
	// "See TheoryOfXxx." is a dangling pointer the model cannot resolve.
	// The assembled prompts of the codes pipeline — the plain prompt and
	// the goal-mode prompt, which embed every kind prompt and the change
	// prompt — must carry no such reference. The "**Theory Storage**"
	// guidance bullet is excluded: it teaches the theory-constant naming
	// convention with illustrative constant names, not a reference to a
	// constant's value. Lines are trimmed before matching because the
	// guidance section indents its sub-bullets.
	scope := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	)
	prompt := scope.Get[SystemPrompt]()
	comps := scope.Get[CodesComponents]()
	for _, text := range []string{
		string(prompt),
		string(GoalSystemPromptText(comps, true)),
	} {
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "- **Theory Storage**") {
				continue
			}
			if strings.Contains(trimmed, "TheoryOf") {
				t.Fatalf("system prompt must not reference theory text constants: %s", trimmed)
			}
		}
	}
}

// TestSessionTreePromptOmitsRemovedPlanKinds verifies the deleted plan
// mechanism left no trace in the prompts the model reads: the session tree
// prompt and its theory text teach the response kind's parent parameter
// alone, and the goal prompt names no plan kind either. Both the removed
// block kinds and the bare word are checked, so prose that reintroduces
// the plan concept fails the test as well as a kind name.
// See TheoryOfSessionTree and TheoryOfCodesComponents.
func TestSessionTreePromptOmitsRemovedPlanKinds(t *testing.T) {
	prompts := map[string]string{
		"session tree prompt": SessionTreeSystemPrompt,
		"session tree theory": TheoryOfSessionTree,
		"goal prompt":         GoalSystemPrompt,
	}
	for name, prompt := range prompts {
		for _, kind := range []string{"new-plan", "plan-op", "plan-entry"} {
			if strings.Contains(prompt, kind) {
				t.Fatalf("the %s still teaches the removed block kind %q", name, kind)
			}
		}
		if strings.Contains(strings.ToLower(prompt), "plan") {
			t.Fatalf("the %s still mentions the removed plan mechanism", name)
		}
	}
}

// TestSystemPromptBlocksOmitParentHeader verifies that the session tree
// prompt directs the model to omit the parent parameter on the kinds
// that do not read it. A block node always hangs under the model node
// that emitted it, so a model that reads the parameter as generally
// available emits it on go-src and ingest blocks for nothing. The
// prompt states the directive and its reason; describing the parameter
// as ineffective would invite the model to keep writing it. The
// asserted phrase sits on one prompt line, because the prompt wraps its
// prose and a phrase split across a line break would never match.
func TestSystemPromptBlocksOmitParentHeader(t *testing.T) {
	prompt := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() codetypes.PartsProvider { return mockPartsProvider{} },
	).Get[SystemPrompt]()
	s := string(prompt)
	if !strings.Contains(s, "Omit the parent parameter there") {
		t.Fatal("the session tree prompt must tell the model to omit the parent parameter on other kinds")
	}
	if strings.Contains(s, "may carry an optional parent") {
		t.Fatal("the session tree prompt must not present the parent parameter as generally available")
	}
}
