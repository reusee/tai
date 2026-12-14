package pipeline

import (
	"errors"
	"testing"

	"github.com/reusee/tai/generators"
)

// nilOnErrorState is an upstream State that returns a nil State with an
// error from both AppendContent and Flush, modeling an implementation that
// breaks the never-return-nil rule of generators.TheoryOfStateImmutability.
// A wrapper is expected to substitute its own receiver for the missing
// chain and return a usable State with the error.
type nilOnErrorState struct{ generators.State }

func (nilOnErrorState) AppendContent(*generators.Content) (generators.State, error) {
	return nil, errors.New("nilOnErrorState append")
}

func (nilOnErrorState) Flush() (generators.State, error) {
	return nil, errors.New("nilOnErrorState flush")
}

// TestDecoratorCapturePreservesChainOnError verifies that decoratorCapture
// survives an upstream that returns a nil State with the error: the wrapper
// must substitute its embedded State so the generation loop's retry gate
// still receives a usable chain. See generators.TheoryOfStateImmutability.
func TestDecoratorCapturePreservesChainOnError(t *testing.T) {
	captured := make([]*generators.Content, 0)
	state := decoratorCapture{State: nilOnErrorState{}, captured: &captured}
	content := &generators.Content{
		Role:  generators.RoleModel,
		Parts: []generators.Part{generators.Text("x")},
	}
	result, err := state.AppendContent(content)
	if err == nil {
		t.Fatal("expected an error from the upstream")
	}
	if result == nil {
		t.Fatal("decoratorCapture returned a nil State on error")
	}
	if len(captured) != 1 || captured[0] != content {
		t.Fatalf("captured %d contents, want the appended content recorded once", len(captured))
	}
}

// TestTestObservingStatePreservesChainOnError verifies that the observing
// test wrapper keeps a usable State when its upstream returns a nil State
// with the error, on both AppendContent and Flush.
// See generators.TheoryOfStateImmutability.
func TestTestObservingStatePreservesChainOnError(t *testing.T) {
	state := testObservingState{upstream: nilOnErrorState{}}
	content := &generators.Content{
		Role:  generators.RoleModel,
		Parts: []generators.Part{generators.Text("x")},
	}
	result, err := state.AppendContent(content)
	if err == nil {
		t.Fatal("expected an error from the upstream append")
	}
	if result == nil {
		t.Fatal("testObservingState returned a nil State on AppendContent error")
	}
	result, err = state.Flush()
	if err == nil {
		t.Fatal("expected an error from the upstream flush")
	}
	if result == nil {
		t.Fatal("testObservingState returned a nil State on Flush error")
	}
}
