package pipeline

import (
	"fmt"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/records"
	"github.com/reusee/tai/tree"
)

// TestRunAttemptNumbersContinueAcrossLoops verifies that attempt numbers
// keep increasing across the loops of a goal: every loop is a fresh run
// writing under its own loop node, and the goal's one tree already
// carries the earlier loops' attempt nodes, so the next loop resumes the
// sequence instead of restarting at 1. See TheoryOfSessionTree.
func TestRunAttemptNumbersContinueAcrossLoops(t *testing.T) {
	newRun := func(continuation SessionTreeContinuation) Run {
		return dscope.New(
			modes.ForTest(t),
			new(Module),
		).Fork(
			func() *records.Recorder { return nil },
			func() SessionTreeContinuation { return continuation },
		).Get[Run]()
	}
	tr := tree.New()
	for loop := 1; loop <= 3; loop++ {
		loopName := fmt.Sprintf("loop-%d", loop)
		next, err := tr.Write("root", loopName, tree.TypeLoop, tree.AuthorProgram, fmt.Sprintf("goal loop %d", loop))
		if err != nil {
			t.Fatalf("loop %d: writing the loop node: %v", loop, err)
		}
		tr = next
		result, runErr := runOnce(newRun(SessionTreeContinuation{Tree: tr, Parent: loopName}), RunOptions{
			Generator:    nil,
			InitialState: generators.NewPrompts("", nil),
			PhaseBuilder: func(g generators.Generator) generators.Phase {
				return appendPhase("《龘靐 summary\nDone.\n龘靐\n")
			},
		})
		if runErr != nil {
			t.Fatalf("loop %d: unexpected error: %v", loop, runErr)
		}
		tr = result.SessionTree
		attempt, ok := tr.Node(fmt.Sprintf("attempt-%d", loop))
		if !ok {
			t.Fatalf("loop %d: expected the attempt node in the session tree", loop)
		}
		if want := fmt.Sprintf("attempt %d", loop); attempt.Content != want {
			t.Fatalf("the attempt number must continue across loops: got %q, want %q", attempt.Content, want)
		}
		if attempt.Parent != loopName {
			t.Fatalf("loop %d: attempt node parent = %q, want %q", loop, attempt.Parent, loopName)
		}
	}
}
