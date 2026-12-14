package generators

import (
	"errors"
	"testing"
)

func TestCountContents(t *testing.T) {
	t.Run("Empty", func(t *testing.T) {
		state := NewPrompts("", nil)
		if count := CountContents(state); count != 0 {
			t.Fatalf("expected 0 contents, got %d", count)
		}
	})

	t.Run("Multiple", func(t *testing.T) {
		state := NewPrompts("", []*Content{
			{Role: RoleUser, Parts: []Part{Text("hello")}},
			{Role: RoleAssistant, Parts: []Part{Text("hi")}},
			{Role: RoleUser, Parts: []Part{Text("bye")}},
		})
		if count := CountContents(state); count != 3 {
			t.Fatalf("expected 3 contents, got %d", count)
		}
	})
}

func TestNewPromptsDoesNotShareInputSlice(t *testing.T) {
	c1 := &Content{Role: RoleUser, Parts: []Part{Text("hello")}}
	contents := []*Content{c1}
	p := NewPrompts("", contents)

	// Mutate the caller's slice. The state must not observe the change.
	contents[0] = &Content{Role: RoleUser, Parts: []Part{Text("mutated")}}

	var got []*Content
	for c := range p.Contents() {
		got = append(got, c)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 content, got %d", len(got))
	}
	if got[0] != c1 {
		t.Fatalf("state observed the caller's mutation")
	}
}

// TestPromptsAppendIsImmutable verifies that AppendContent returns a new
// state and leaves the receiver unchanged, so a captured state stays a
// usable snapshot across a retry. See TheoryOfStateImmutability.
func TestPromptsAppendIsImmutable(t *testing.T) {
	base := NewPrompts("system", []*Content{
		{Role: RoleUser, Parts: []Part{Text("hello")}},
	})
	derived, err := base.AppendContent(&Content{
		Role:  RoleModel,
		Parts: []Part{Text("hi")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := CountContents(base); n != 1 {
		t.Fatalf("AppendContent mutated the receiver: base holds %d contents", n)
	}
	if n := CountContents(derived); n != 2 {
		t.Fatalf("derived state holds %d contents, want 2", n)
	}
}

// errorAfterNState wraps a State and fails AppendContent after maxCalls
// successful calls, for testing that a generator preserves the partial
// state when AppendContent fails mid-stream. Every call returns a new
// instance, so the double obeys TheoryOfStateImmutability and the input
// state remains an unchanged snapshot.
type errorAfterNState struct {
	State
	calls    int
	maxCalls int
}

func (s *errorAfterNState) AppendContent(content *Content) (State, error) {
	if s.calls >= s.maxCalls {
		return s, errors.New("append content failed")
	}
	inner, err := s.State.AppendContent(content)
	if err != nil {
		return s, err
	}
	return &errorAfterNState{
		State:    inner,
		calls:    s.calls + 1,
		maxCalls: s.maxCalls,
	}, nil
}
