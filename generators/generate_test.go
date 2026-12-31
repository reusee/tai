package generators

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/modes"
)

type alwaysRetryableGenerator struct {
	calls *int
}

func (g *alwaysRetryableGenerator) Spec() Spec { return Spec{} }
func (g *alwaysRetryableGenerator) CountTokens(string) (int, error) {
	return 0, nil
}
func (g *alwaysRetryableGenerator) Generate(ctx context.Context, state State, options *GenerateOptions) (State, error) {
	*g.calls++
	return nil, errors.Join(errors.New("no output"), ErrRetryable)
}

func TestBuildGenerateDoesNotRetry(t *testing.T) {
	// Retry belongs to the generator implementations, each wrapping its
	// API call in Retrier.Do; the phase makes one Generate call, so a
	// retryable error surfaces immediately. See TheoryOfGenerateRetry.
	calls := 0
	gen := &alwaysRetryableGenerator{calls: &calls}

	// generators.Module embeds the configs, nets, logs, debugs, apps, and
	// flags modules, so new(Module) alone resolves every provider
	// dependency; modes.ForTest supplies the *testing.T that logs.Writer
	// consumes, routing test logs to t.Output.
	buildGenerate := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Get[BuildGenerate]()
	phase := buildGenerate(gen, nil)(nil)

	_, state, err := phase(context.Background(), NewPrompts("", nil))
	if err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Fatalf("expected 1 generate call (no retry in the phase), got %d", calls)
	}
	if state == nil {
		t.Fatal("expected non-nil state")
	}
}

type succeedGenerator struct{}

func (g *succeedGenerator) Spec() Spec { return Spec{} }
func (g *succeedGenerator) CountTokens(string) (int, error) {
	return 0, nil
}
func (g *succeedGenerator) Generate(ctx context.Context, state State, options *GenerateOptions) (State, error) {
	return state, nil
}

func TestBuildGenerateSuccess(t *testing.T) {
	buildGenerate := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Get[BuildGenerate]()
	phase := buildGenerate(new(succeedGenerator), nil)(nil)

	nextPhase, state, err := phase(context.Background(), NewPrompts("", nil))
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}
	if nextPhase != nil {
		t.Fatal("expected nil next phase when cont is nil")
	}
	if _, ok := state.(RedoCheckpoint); !ok {
		t.Fatalf("expected a RedoCheckpoint, got %T", state)
	}
}

type nonRetryableErrorGenerator struct{}

func (g *nonRetryableErrorGenerator) Spec() Spec { return Spec{} }
func (g *nonRetryableErrorGenerator) CountTokens(string) (int, error) {
	return 0, nil
}
func (g *nonRetryableErrorGenerator) Generate(ctx context.Context, state State, options *GenerateOptions) (State, error) {
	return nil, errors.New("fatal error")
}

func TestBuildGenerateNonRetryableErrorReturnsState(t *testing.T) {
	// When generator.Generate returns an error, the phase must return the
	// input state (not nil) so that callers like loops.Run can pass a valid
	// state to OnPhaseError.
	gen := &nonRetryableErrorGenerator{}

	buildGenerate := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Get[BuildGenerate]()
	phase := buildGenerate(gen, nil)(nil)

	initialState := NewPrompts("", nil)
	_, state, err := phase(context.Background(), initialState)
	if err == nil {
		t.Fatal("expected error")
	}
	if state == nil {
		t.Fatal("expected non-nil state on non-retryable error, got nil")
	}
}

type partialOutputGenerator struct {
	calls *int
}

func (g *partialOutputGenerator) Spec() Spec { return Spec{} }
func (g *partialOutputGenerator) CountTokens(string) (int, error) {
	return 0, nil
}
func (g *partialOutputGenerator) Generate(ctx context.Context, state State, options *GenerateOptions) (State, error) {
	*g.calls++
	newState, err := state.AppendContent(&Content{
		Role:  RoleAssistant,
		Parts: []Part{Text("partial output")},
	})
	if err != nil {
		return nil, err
	}
	return newState, errors.New("stream error")
}

func TestBuildGenerateErrorPreservesPartialOutput(t *testing.T) {
	calls := 0
	gen := &partialOutputGenerator{calls: &calls}

	buildGenerate := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Get[BuildGenerate]()
	phase := buildGenerate(gen, nil)(nil)

	initialState := NewPrompts("", nil)
	_, state, err := phase(context.Background(), initialState)
	if err == nil {
		t.Fatal("expected error")
	}
	if state == nil {
		t.Fatal("expected non-nil state")
	}
	// The returned state must contain the partial output so the caller
	// (loops.Run) can detect the content increase and trigger a retry
	// with summarization.
	found := false
	for c := range state.Contents() {
		for _, p := range c.Parts {
			if text, ok := p.(Text); ok && strings.Contains(string(text), "partial output") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected partial output in returned state")
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}
