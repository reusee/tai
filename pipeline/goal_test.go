package pipeline

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/reusee/prompts"
	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/changes"
	"github.com/reusee/tai/tree"
)

// doneResult builds a Result whose only remaining block is a done block:
// the done kind is not consumed by any component, so it lands in
// RemainingBlocks where the goal runner detects it. See TheoryOfGoalMode.
func doneResult() Result {
	return Result{
		RemainingBlocks: []blocks.Block{{Kind: "done"}},
	}
}

// doneWithChangesResult builds a Result that declares done while carrying
// applied changes, so the declaring loop does not end the run under the
// done-without-changes rule and instead enters verification. See
// TheoryOfGoalMode.
func doneWithChangesResult() Result {
	ret := doneResult()
	ret.Diffs = []changes.FileDiff{{Path: "a.go"}}
	return ret
}

func TestRunGoalRotatesReviewModelsPerReviewLoop(t *testing.T) {
	calls := 0
	var reviewModels []string
	result := RunGoal(context.Background(), GoalOptions{
		Output:       &bytes.Buffer{},
		ReviewModels: []string{"review-a", "review-b"},
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, reviewModel string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			reviewModels = append(reviewModels, reviewModel)
			switch calls {
			case 1:
				// The default model declares done with changes; the
				// next loop opens the review phase.
				return doneWithChangesResult(), nil, nil
			case 2:
				// Corrections without a done block: the review phase
				// continues, and the next loop takes the next model
				// instead of reviewing the corrections it just made.
				return Result{Diffs: []changes.FileDiff{{Path: "a.go"}}}, nil, nil
			case 3, 4:
				// More declarations with changes keep the rotation
				// going.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved by the final change-free done loop")
	}
	// A five-loop run made changes before its done loop, so the goal
	// hands the decision to a fresh run, whose single done loop settles
	// the goal. The fresh run starts with no review phase, so it runs on
	// the default model. See TheoryOfGoalRuns.
	if calls != 6 {
		t.Fatalf("ran %d loops, want 6", calls)
	}
	if result.RunsRun != 2 {
		t.Fatalf("RunsRun = %d, want 2", result.RunsRun)
	}
	want := []string{"", "review-a", "review-b", "review-a", "review-b", ""}
	if !slices.Equal(reviewModels, want) {
		t.Fatalf("review models = %v, want %v", reviewModels, want)
	}
}

func TestRunGoalAbandonedLoopKeepsReviewModel(t *testing.T) {
	calls := 0
	var reviewModels []string
	result := RunGoal(context.Background(), GoalOptions{
		Output:       &bytes.Buffer{},
		ReviewModels: []string{"review-a", "review-b"},
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, reviewModel string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			reviewModels = append(reviewModels, reviewModel)
			switch calls {
			case 1:
				// The default model declares done with changes; the next
				// loop opens the review phase.
				return doneWithChangesResult(), nil, nil
			case 2:
				// The first review loop abandons its first attempt, so the
				// rotation must not step.
				return Result{}, nil, &FirstAttemptAbandonedError{
					Reason: "the response ended without the summary block",
				}
			case 3:
				// The retrying loop completes normally and declares the
				// goal again; the following review loop takes the second
				// model.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved by the final change-free done loop")
	}
	// The four-loop run hands the decision to a fresh run, whose single
	// done loop settles the goal on the default model. See
	// TheoryOfGoalRuns.
	if calls != 5 {
		t.Fatalf("ran %d loops, want 5", calls)
	}
	want := []string{"", "review-a", "review-a", "review-b", ""}
	if !slices.Equal(reviewModels, want) {
		t.Fatalf("review models = %v, want %v", reviewModels, want)
	}
}

func TestRunGoalConfirmsDoneAfterVerificationLoop(t *testing.T) {
	output := &bytes.Buffer{}
	calls := 0
	var feedbacks []GoalFeedback
	var reviewModels []string
	result := RunGoal(context.Background(), GoalOptions{
		Output:       output,
		ReviewModels: []string{"review-model"},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, reviewModel string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			reviewModels = append(reviewModels, reviewModel)
			if calls == 1 {
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved when a one-loop run emits a change-free done block")
	}
	// The two-loop run made changes before its done loop, so the goal
	// hands the decision to a fresh run whose single done loop settles
	// it. See TheoryOfGoalRuns.
	if result.RunsRun != 2 {
		t.Fatalf("RunsRun = %d, want 2", result.RunsRun)
	}
	if result.LoopsRun != 3 {
		t.Fatalf("ran %d loops, want 3", result.LoopsRun)
	}
	if len(feedbacks) != 3 {
		t.Fatalf("got %d generate calls, want 3", len(feedbacks))
	}
	if feedbacks[0] != "" {
		t.Fatalf("first loop feedback = %q, want empty", feedbacks[0])
	}
	if !strings.Contains(string(feedbacks[1]), "done block") {
		t.Fatalf("verification loop feedback must carry the done verification prompt, got %q", feedbacks[1])
	}
	if !strings.Contains(string(feedbacks[1]), "Verification is the primary work") {
		t.Fatalf("verification loop feedback must state that verification is the primary work, got %q", feedbacks[1])
	}
	// The fresh run starts from the initial context alone. See
	// TheoryOfGoalRuns.
	if feedbacks[2] != "" {
		t.Fatalf("the fresh run's feedback = %q, want empty", feedbacks[2])
	}
	if reviewModels[0] != "" {
		t.Fatalf("first loop review model = %q, want empty: the declaring loop runs on the default model", reviewModels[0])
	}
	if reviewModels[1] != "review-model" {
		t.Fatalf("verification loop review model = %q, want \"review-model\"", reviewModels[1])
	}
	if reviewModels[2] != "" {
		t.Fatalf("the fresh run's review model = %q, want empty", reviewModels[2])
	}
	if !strings.Contains(output.String(), "Goal Achieved") {
		t.Fatal("output must report the achieved goal")
	}
}

func TestRunGoalCarriesErrorFeedback(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls == 1 {
				return Result{}, nil, errors.New("api down")
			}
			return doneResult(), nil, nil
		},
	})
	if !strings.Contains(string(feedbacks[1]), "previous goal loop failed") {
		t.Fatalf("feedback after failure must carry the failure note, got %q", feedbacks[1])
	}
}

// TestRunGoalLoopFailureAddsNoGoalNode verifies that a failed goal loop
// leaves no goal structure node at the tree root: the loop's own subtree
// already records the error as its run-error event node, so the runner's
// failure note adds nothing to the goal tree. Every loop-failure route
// applies — a plain error, a disk-change handoff, and a context-exceeded
// handoff. See TheoryOfGoalMode.
func TestRunGoalLoopFailureAddsNoGoalNode(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"error", errors.New("api down")},
		{"disk change", &DiskChangeHandoffError{Err: errors.New("disk changed")}},
		{"context exceeded", &ContextExceededError{Err: errors.New("context exceeded")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			result := RunGoal(context.Background(), GoalOptions{
				Output:   &bytes.Buffer{},
				GoalTree: func(*tree.Tree) {},
				Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
					calls++
					if calls == 1 {
						return Result{}, nil, tc.err
					}
					return doneResult(), nil, nil
				},
			})
			if !result.Achieved {
				t.Fatal("goal must be achieved")
			}
			for _, n := range result.Tree.ByType(tree.TypeGoal) {
				if strings.Contains(n.Content, "Goal loop 1 failed") || strings.Contains(n.Content, "Ended Early") {
					t.Fatalf("loop failure must add no goal node, got %q", n.Content)
				}
			}
		})
	}
}

// TestRunGoalLoopNotesHangUnderLoopNode verifies that a note about one
// loop's outcome — a loop that applied no change blocks without emitting a
// done block, left blocks unprocessed, or produced uncorrected malformed
// blocks — is a loop-note structure node under the loop's node, not a goal
// node under the tree root: it describes that loop, so its tree position
// attributes it to the loop. See TheoryOfGoalMode.
func TestRunGoalLoopNotesHangUnderLoopNode(t *testing.T) {
	cases := []struct {
		name   string
		result Result
		want   string
	}{
		{
			name:   "no done block",
			result: Result{},
			want:   "applied no change blocks and emitted no done block",
		},
		{
			name: "parse errors",
			result: Result{
				ParseErrors: []*blocks.BlockParseError{{BlockKind: "change", Boundary: "甲子"}},
			},
			want: "malformed block(s) could not be corrected",
		},
		{
			name: "unprocessed blocks",
			result: Result{
				RemainingBlocks:   []blocks.Block{{Kind: "mystery"}},
				UnprocessedBlocks: []blocks.Block{{Kind: "mystery"}},
			},
			want: "not processed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			result := RunGoal(context.Background(), GoalOptions{
				Output:   &bytes.Buffer{},
				GoalTree: func(*tree.Tree) {},
				Generate: func(_ context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
					calls++
					if calls == 1 {
						return tc.result, nil, nil
					}
					return doneResult(), nil, nil
				},
			})
			if !result.Achieved {
				t.Fatal("goal must be achieved by a later change-free done loop")
			}
			loop, ok := result.Tree.Node("loop-1")
			if !ok {
				t.Fatal("expected a loop-1 node")
			}
			found := false
			for _, child := range loop.Children() {
				if child.Type == tree.TypeLoopNote && strings.Contains(child.Content, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected a loop-note under loop-1 containing %q", tc.want)
			}
			for _, n := range result.Tree.ByType(tree.TypeGoal) {
				if strings.Contains(n.Content, tc.want) {
					t.Fatalf("the loop note must not be a goal node, got %q", n.Content)
				}
			}
		})
	}
}

func TestRunGoalFirstAttemptAbandonedRetriesNextLoop(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls == 1 {
				return Result{}, nil, &FirstAttemptAbandonedError{
					Reason: "the response ended without the summary block",
				}
			}
			return doneResult(), nil, nil
		},
	})
	// The abandoned loop is retried by the next loop of the same run; the
	// two-loop run then hands the decision to a fresh run, whose single
	// done loop settles the goal. See TheoryOfGoalRuns.
	if calls != 3 {
		t.Fatalf("ran %d loops, want 3: the abandoned loop must be retried by the next loop", calls)
	}
	if !result.Achieved {
		t.Fatal("the retrying loop must achieve the goal")
	}
	if !strings.Contains(string(feedbacks[1]), "first attempt abandoned") {
		t.Fatalf("the retrying loop's feedback must carry the abandonment, got %q", feedbacks[1])
	}
	if feedbacks[2] != "" {
		t.Fatalf("the fresh run's feedback = %q, want empty", feedbacks[2])
	}
}

func TestRunGoalCarriesPreviousLoopSummaries(t *testing.T) {
	calls := 0
	var summaries []GoalLoopSummaries
	RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, s GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			summaries = append(summaries, s)
			switch calls {
			case 1:
				return Result{}, []AttemptStat{
					{Attempt: 1, Summary: "explored the parser"},
					{Attempt: 2},
					{Attempt: 3, Summary: "fixed the boundary bug"},
				}, errors.New("api down")
			case 2:
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	// The three-loop run hands the decision to a fresh run, whose single
	// done loop settles the goal. See TheoryOfGoalRuns.
	if calls != 4 {
		t.Fatalf("ran %d loops, want 4", calls)
	}
	if len(summaries[0]) != 0 {
		t.Fatalf("first loop must see no summaries, got %v", summaries[0])
	}
	if len(summaries[1]) != 2 {
		t.Fatalf("second loop must see 2 summaries, got %d", len(summaries[1]))
	}
	if summaries[1][0] != (GoalLoopSummary{Loop: 1, Text: "explored the parser"}) ||
		summaries[1][1] != (GoalLoopSummary{Loop: 1, Text: "fixed the boundary bug"}) {
		t.Fatalf("summaries = %+v, want the two non-empty loop-1 attempt summaries", summaries[1])
	}
	if len(summaries[2]) != 2 {
		t.Fatalf("verification loop must still see 2 summaries, got %d", len(summaries[2]))
	}
	// The fresh run inherits no summaries: runs share no prompt material.
	// See TheoryOfGoalRuns.
	if len(summaries[3]) != 0 {
		t.Fatalf("the fresh run must see no summaries, got %v", summaries[3])
	}
}

func TestRunGoalStopsAfterConsecutiveSameErrors(t *testing.T) {
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			return Result{}, nil, errors.New("persistent failure")
		},
	})
	if calls != maxConsecutiveGoalErrors {
		t.Fatalf("ran %d loops, want %d", calls, maxConsecutiveGoalErrors)
	}
	if result.LoopsRun != maxConsecutiveGoalErrors {
		t.Fatalf("LoopsRun = %d, want %d", result.LoopsRun, maxConsecutiveGoalErrors)
	}
	if result.Achieved {
		t.Fatal("goal must not be achieved")
	}
}

func TestRunGoalDiskChangeHandoffFeedsNextLoop(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			switch calls {
			case 1, 2:
				return Result{}, nil, &DiskChangeHandoffError{
					Err:     &changes.DiskChangedError{Path: "a.go"},
					Handoff: &Handoff{Prompt: "handoff notes from the interrupted loop"},
				}
			case 3:
				return Result{}, nil, errors.New("boom")
			case 4:
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal should be achieved")
	}
	// The disk-change handoff must not count toward the consecutive-error
	// bound: two handoffs plus one ordinary error leave room for the run
	// to confirm its own goal, and the fresh run's single done loop then
	// settles the goal. See TheoryOfGoalRuns.
	if calls != 6 {
		t.Fatalf("expected 6 loops (2 handoffs, 1 error, done, verification, fresh run), got %d", calls)
	}
	if result.RunsRun != 2 {
		t.Fatalf("RunsRun = %d, want 2", result.RunsRun)
	}
	if !strings.Contains(string(feedbacks[1]), "a.go") || !strings.Contains(string(feedbacks[1]), "handoff notes") {
		t.Fatalf("the handoff feedback must carry the disk change and the handoff notes, got %q", feedbacks[1])
	}
	if !strings.Contains(string(feedbacks[3]), "boom") {
		t.Fatalf("the ordinary error must still feed back, got %q", feedbacks[3])
	}
}

func TestRunGoalParseErrorsOverturnDoneDeclaration(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls == 2 {
				return Result{
					ParseErrors: []*blocks.BlockParseError{
						{BlockKind: "change", Boundary: "甲子"},
					},
				}, nil, nil
			}
			if calls >= 4 {
				// The change-free done block ends the run, and the fresh
				// run's own done loop settles the goal. See
				// TheoryOfGoalRuns.
				return doneResult(), nil, nil
			}
			// The declaring loops carry applied changes; a done block
			// without changes would end the run directly. See
			// TheoryOfGoalMode.
			return doneWithChangesResult(), nil, nil
		},
	})
	if !strings.Contains(string(feedbacks[2]), "malformed block(s)") {
		t.Fatalf("feedback after parse errors must carry the re-emit note, got %q", feedbacks[2])
	}
	// Loop 1 declares done with changes, loop 2's parse errors force a
	// re-emit before any completion, loop 3 declares again with
	// changes, loop 4 emits the change-free done block that ends the
	// run, and loop 5 is the fresh run's single done loop that settles
	// the goal.
	if calls != 5 {
		t.Fatalf("ran %d loops, want 5", calls)
	}
}

func TestRunGoalUnprocessedBlockOverturnsDoneDeclaration(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls == 1 {
				return Result{
					RemainingBlocks:   []blocks.Block{{Kind: "done"}, {Kind: "mystery"}},
					UnprocessedBlocks: []blocks.Block{{Kind: "mystery"}},
				}, nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if calls < 2 {
		t.Fatalf("expected a correction loop before completion, got %d loop(s)", calls)
	}
	if !strings.Contains(string(feedbacks[1]), "not processed") {
		t.Fatalf("second loop feedback should mention unprocessed blocks, got %q", feedbacks[1])
	}
	if !result.Achieved {
		t.Fatal("expected a later clean done loop to achieve the goal")
	}
}

func TestRunGoalUnprocessedBlockWithoutDoneGetsFeedback(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(_ context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls == 1 {
				return Result{
					RemainingBlocks:   []blocks.Block{{Kind: "mystery"}},
					UnprocessedBlocks: []blocks.Block{{Kind: "mystery"}},
				}, nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if len(feedbacks) < 2 {
		t.Fatalf("expected a correction loop, got %d loop(s)", len(feedbacks))
	}
	if !strings.Contains(string(feedbacks[1]), "not processed") {
		t.Fatalf("feedback should mention unprocessed blocks, got %q", feedbacks[1])
	}
	if !strings.Contains(string(feedbacks[1]), "mystery") {
		t.Fatalf("feedback should name the unavailable kind, got %q", feedbacks[1])
	}
	if !result.Achieved {
		t.Fatal("expected a later clean done loop to achieve the goal")
	}
}

func TestRunGoalChangeFreeLoopWithoutDoneContinues(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls == 1 {
				// The silent loop: no changes, no done block.
				return Result{}, nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	// The silent loop continues into the next loop of its run; the
	// two-loop run then hands the decision to a fresh run. See
	// TheoryOfGoalRuns.
	if calls != 3 {
		t.Fatalf("ran %d loops, want 3: the silent loop must continue into the next loop", calls)
	}
	if !result.Achieved {
		t.Fatal("the run must end achieved on the later change-free done block")
	}
	if !strings.Contains(string(feedbacks[1]), "NO change blocks and NO done block") {
		t.Fatalf("the loop after the silent loop must carry the model-output-failure feedback, got %q", feedbacks[1])
	}
}

func TestRunGoalVerifiesCorrectionsUntilChangeFreeDone(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			switch calls {
			case 1:
				return doneWithChangesResult(), nil, nil
			case 2:
				// The verification loop corrects an error without
				// declaring done.
				return Result{Diffs: []changes.FileDiff{{Path: "b.go"}}}, nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved after the corrections are verified")
	}
	// The three-loop run hands the decision to a fresh run, whose single
	// done loop settles the goal. See TheoryOfGoalRuns.
	if result.LoopsRun != 4 {
		t.Fatalf("ran %d loops, want 4", result.LoopsRun)
	}
	if !strings.Contains(string(feedbacks[1]), "Verification is the primary work") {
		t.Fatalf("the loop after a done-with-changes loop must carry the verification prompt, got %q", feedbacks[1])
	}
	if !strings.Contains(string(feedbacks[1]), "a.go") {
		t.Fatalf("the verification loop must carry the declaring loop's diff, got %q", feedbacks[1])
	}
	if !strings.Contains(string(feedbacks[2]), "corrections are unverified") {
		t.Fatalf("the loop after a corrections-only loop must review those corrections, got %q", feedbacks[2])
	}
	if !strings.Contains(string(feedbacks[2]), "b.go") {
		t.Fatalf("the loop after a corrections-only loop must carry the corrections' diff, got %q", feedbacks[2])
	}
	if feedbacks[3] != "" {
		t.Fatalf("the fresh run's feedback = %q, want empty", feedbacks[3])
	}
}

func TestRunGoalDryRunChangeDoesNotBlockDone(t *testing.T) {
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(_ context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			if calls == 1 {
				return Result{RemainingBlocks: []blocks.Block{{Kind: "done"}, {Kind: "change"}}}, nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if calls != 1 {
		t.Fatalf("expected dry-run change blocks not to block done, got %d loop(s)", calls)
	}
	if !result.Achieved {
		t.Fatal("expected the dry-run delivery to achieve the goal")
	}
}

// TestRunGoalDoneWithoutChangesEndsRun verifies the done-without-changes
// rule: a done block emitted by a loop that applied no change blocks ends
// the run in that loop. The declaring loop just read the current
// filesystem state through a fresh scope and concluded without changes,
// so a verification loop would only repeat the same analysis. See
// TheoryOfGoalMode.
func TestRunGoalDoneWithoutChangesEndsRun(t *testing.T) {
	output := &bytes.Buffer{}
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: output,
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			return doneResult(), nil, nil
		},
	})
	if calls != 1 {
		t.Fatalf("ran %d loops, want 1: a done block without applied changes must not trigger a verification loop", calls)
	}
	if result.LoopsRun != 1 {
		t.Fatalf("LoopsRun = %d, want 1", result.LoopsRun)
	}
	if !result.Achieved {
		t.Fatal("the done block must mark the goal achieved")
	}
	if !strings.Contains(output.String(), "Goal Achieved") {
		t.Fatal("output must report the achieved goal")
	}
}

// TestGoalReviewDiffPromptCarriesDiff checks the review-phase feedback: the
// previous loop's diff reaches the next loop's system prompt in full, the
// declaring case and the corrections case open differently, both name the
// diff's design errors and implementation errors as the review target, both
// carry the shared verification instruction, and no diff is cut short. See
// TheoryOfGoalMode.
func TestGoalReviewDiffPromptCarriesDiff(t *testing.T) {
	diffs := []changes.FileDiff{
		{
			Path:          "a.go",
			Current:       []byte("package a\n"),
			CurrentExists: true,
		},
	}
	formatted := changes.FormatFileDiffs(diffs)

	declared := string(goalReviewDiffPrompt(true, diffs))
	if !strings.Contains(declared, formatted) {
		t.Fatal("the declaring loop's diff must reach the review prompt verbatim")
	}
	if !strings.Contains(declared, "declared the goal achieved") {
		t.Fatal("the declaring case must state that the previous loop declared done")
	}

	corrections := string(goalReviewDiffPrompt(false, diffs))
	if !strings.Contains(corrections, formatted) {
		t.Fatal("the corrections diff must reach the review prompt verbatim")
	}
	if strings.Contains(corrections, "declared the goal achieved") {
		t.Fatal("the corrections case must not claim a done declaration")
	}
	if !strings.Contains(corrections, "corrections are unverified") {
		t.Fatal("the corrections case must state that the corrections are unverified")
	}

	for _, prompt := range []string{declared, corrections} {
		if !strings.Contains(prompt, goalVerificationPrompt) {
			t.Fatal("both cases must carry the shared verification instruction")
		}
		if !strings.Contains(prompt, "design errors and implementation errors") {
			t.Fatal("both cases must name design errors and implementation errors as the review target")
		}
	}

	big := []changes.FileDiff{
		{
			Path:          "big.go",
			Current:       []byte(strings.Repeat("var x = 1\n", 8000)),
			CurrentExists: true,
		},
	}
	bigFormatted := changes.FormatFileDiffs(big)
	if !strings.Contains(string(goalReviewDiffPrompt(true, big)), bigFormatted) {
		t.Fatal("the review prompt must carry the whole diff without truncation")
	}
}

func TestRunGoalDoneWithChangesDoesNotEndRun(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			if calls < 3 {
				// Every loop applies changes and declares done; none of
				// them may end the run.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved by the final change-free done loop")
	}
	// The three-loop run hands the decision to a fresh run, whose single
	// done loop settles the goal. See TheoryOfGoalRuns.
	if result.LoopsRun != 4 {
		t.Fatalf("ran %d loops, want 4: a done block with changes never ends the run", result.LoopsRun)
	}
	for i := 1; i < 3; i++ {
		if !strings.Contains(string(feedbacks[i]), "Verification is the primary work") {
			t.Fatalf("loop %d feedback must carry the verification prompt, got %q", i+1, feedbacks[i])
		}
	}
	if feedbacks[3] != "" {
		t.Fatalf("the fresh run's feedback = %q, want empty", feedbacks[3])
	}
}

func TestRunGoalContinuesWhenLoopAppliesChanges(t *testing.T) {
	calls := 0
	RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			switch calls {
			case 1:
				return Result{
					Diffs: []changes.FileDiff{{Path: "a.go"}},
				}, nil, nil
			case 2:
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	// Loop 1 applies changes and continues; loop 2 declares done; loop 3
	// confirms; the three-loop run hands the decision to loop 4, the
	// fresh run's single done loop. See TheoryOfGoalRuns.
	if calls != 4 {
		t.Fatalf("ran %d loops, want 4", calls)
	}
}

func TestRunGoalSilentVerificationLoopContinues(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			switch calls {
			case 1:
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), nil, nil
			case 2:
				// The verification loop goes silent: no changes, no
				// done block — a model output failure.
				return Result{}, nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	// The silent verification loop continues into its run's third loop,
	// which then hands the decision to a fresh run. See TheoryOfGoalRuns.
	if calls != 4 {
		t.Fatalf("ran %d loops, want 4: the silent verification loop must continue", calls)
	}
	if !result.Achieved {
		t.Fatal("the run must end achieved on the later change-free done block")
	}
	if !strings.Contains(string(feedbacks[1]), "Verification is the primary work") {
		t.Fatalf("the loop after the declaration must carry the verification prompt, got %q", feedbacks[1])
	}
	if !strings.Contains(string(feedbacks[2]), "NO change blocks and NO done block") {
		t.Fatalf("the loop after the silent verification loop must carry the model-output-failure feedback, got %q", feedbacks[2])
	}
}

func TestRunGoalAggregatesStatsWithLoopNumbers(t *testing.T) {
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			stats := []AttemptStat{{Attempt: 1, PromptTokens: 10}}
			if calls == 1 {
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), stats, nil
			}
			return doneResult(), stats, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved")
	}
	// Three loops across two runs: the loop numbers continue across the
	// runs, so every attempt names its goal-wide loop. See
	// TheoryOfGoalRuns.
	if len(result.Stats) != 3 {
		t.Fatalf("got %d stats, want 3", len(result.Stats))
	}
	if result.Stats[0].Loop != 1 || result.Stats[1].Loop != 2 || result.Stats[2].Loop != 3 {
		t.Fatalf("Loop fields = %d, %d, %d; want 1, 2, 3",
			result.Stats[0].Loop, result.Stats[1].Loop, result.Stats[2].Loop)
	}
}

// TestRunGoalAttemptStatsContinueAcrossLoops verifies that the goal's
// aggregated attempt statistics number the attempts in one increasing
// sequence across loops, matching the session tree's attempt nodes: a
// later loop's attempts continue the earlier loops' numbering instead of
// restarting at 1. See TheoryOfAttemptStatistics.
func TestRunGoalAttemptStatsContinueAcrossLoops(t *testing.T) {
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			stats := []AttemptStat{{Attempt: 1}}
			if calls == 1 {
				return doneWithChangesResult(), stats, nil
			}
			return doneResult(), stats, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved")
	}
	if calls != 3 {
		t.Fatalf("ran %d loops, want 3: a two-loop run and a one-loop run", calls)
	}
	if len(result.Stats) != 3 {
		t.Fatalf("got %d stats, want 3", len(result.Stats))
	}
	for i, stat := range result.Stats {
		if stat.Attempt != i+1 {
			t.Fatalf("stat %d attempt = %d, want %d", i, stat.Attempt, i+1)
		}
		if stat.Loop != i+1 {
			t.Fatalf("stat %d loop = %d, want %d", i, stat.Loop, i+1)
		}
	}
}

// TestRunGoalReportsTreeThroughObserver verifies that the goal tree
// observer receives the run's session tree after each progress message
// is recorded as a goal structure node, so a display front-end renders
// the same tree the pipeline writes. See TheoryOfGoalMode and
// TheoryOfLoopEvents.
func TestRunGoalReportsTreeThroughObserver(t *testing.T) {
	output := &bytes.Buffer{}
	var trees []*tree.Tree
	result := RunGoal(context.Background(), GoalOptions{
		Output: output,
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			return doneResult(), []AttemptStat{{Attempt: 1, PromptTokens: 10}}, nil
		},
		GoalTree: func(tr *tree.Tree) {
			trees = append(trees, tr)
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved")
	}
	if len(trees) == 0 {
		t.Fatal("expected the observer to receive trees")
	}
	// A done block emitted by a loop that applied no change blocks
	// achieves the goal directly: the achieved verdict is the only goal
	// node.
	var goalTexts []string
	for _, n := range trees[len(trees)-1].ByType(tree.TypeGoal) {
		goalTexts = append(goalTexts, n.Content)
	}
	if len(goalTexts) == 0 || !strings.Contains(goalTexts[len(goalTexts)-1], "Goal Achieved") {
		t.Fatalf("expected the achieved verdict as a goal node, got %v", goalTexts)
	}
	if output.Len() != 0 {
		t.Fatalf("expected the output writer to stay empty when the observer is set, got %q", output.String())
	}
}

func TestRunGoalReviewModelStickyAfterOverturnedDeclaration(t *testing.T) {
	calls := 0
	var reviewModels []string
	RunGoal(context.Background(), GoalOptions{
		Output:       &bytes.Buffer{},
		ReviewModels: []string{"review-model"},
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, reviewModel string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			reviewModels = append(reviewModels, reviewModel)
			if calls == 2 {
				return Result{
					ParseErrors: []*blocks.BlockParseError{
						{BlockKind: "change", Boundary: "甲子"},
					},
				}, nil, nil
			}
			if calls >= 4 {
				// The change-free done block ends the run, and the fresh
				// run's own done loop settles the goal. See
				// TheoryOfGoalRuns.
				return doneResult(), nil, nil
			}
			// The declaring loops carry applied changes; a done block
			// without changes would end the run directly. See
			// TheoryOfGoalMode.
			return doneWithChangesResult(), nil, nil
		},
	})
	// Loop 1 declares done with changes, loop 2's parse errors force a
	// re-emit, loop 3 declares again with changes, loop 4 emits the
	// change-free done block that ends the run, and loop 5 is the fresh
	// run's single done loop.
	if calls != 5 {
		t.Fatalf("ran %d loops, want 5", calls)
	}
	if reviewModels[0] != "" {
		t.Fatalf("first loop review model = %q, want empty", reviewModels[0])
	}
	for i := 1; i < 4; i++ {
		if reviewModels[i] != "review-model" {
			t.Fatalf("loop %d review model = %q, want \"review-model\" (the switch is sticky)", i+1, reviewModels[i])
		}
	}
	// The fresh run starts with no review phase. See TheoryOfGoalRuns.
	if reviewModels[4] != "" {
		t.Fatalf("the fresh run's review model = %q, want empty", reviewModels[4])
	}
}

func TestRunGoalPostDoneLoopsKeepDefaultModelWithoutReviewModel(t *testing.T) {
	calls := 0
	var reviewModels []string
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, reviewModel string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			reviewModels = append(reviewModels, reviewModel)
			calls++
			if calls == 1 {
				// The declaring loop carries applied changes; a done
				// block without changes would end the run directly. See
				// TheoryOfGoalMode.
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved when a run emits a change-free done block")
	}
	// The two-loop run hands the decision to a fresh run, whose single
	// done loop settles the goal. See TheoryOfGoalRuns.
	if result.LoopsRun != 3 {
		t.Fatalf("ran %d loops, want 3", result.LoopsRun)
	}
	for i, model := range reviewModels {
		if model != "" {
			t.Fatalf("loop %d review model = %q, want empty (no review model configured)", i+1, model)
		}
	}
}

func TestGoalSystemPromptContent(t *testing.T) {
	if !strings.Contains(GoalSystemPrompt, "Goal-Directed Multi-Loop Execution") {
		t.Fatal("GoalSystemPrompt must contain the goal-directed multi-loop header")
	}
	if !strings.Contains(GoalSystemPrompt, `kind "done"`) {
		t.Fatal("GoalSystemPrompt must describe the done block kind")
	}
	if !strings.Contains(GoalSystemPrompt, "without applying any change block") {
		t.Fatal("GoalSystemPrompt must address a loop that ends without applying any change block")
	}
	if !strings.Contains(GoalSystemPrompt, "does NOT end the run") {
		t.Fatal("GoalSystemPrompt must state that a change-free loop without a done block continues the run")
	}
	if !strings.Contains(GoalSystemPrompt, "applies no change blocks") {
		t.Fatal("GoalSystemPrompt must state the change-free done termination rule")
	}
	if !strings.Contains(GoalSystemPrompt, "gap analysis") {
		t.Fatal("GoalSystemPrompt must require a gap analysis before the done block")
	}
	if !strings.Contains(GoalSystemPrompt, "what was NOT done") {
		t.Fatal("GoalSystemPrompt must require checking what was not done against the original goal")
	}
	if !strings.Contains(GoalSystemPrompt, "Inquiry tasks are goals too") {
		t.Fatal("GoalSystemPrompt must state that inquiry tasks also end with a done block")
	}
	if !strings.Contains(GoalSystemPrompt, "a summary block alone never ends the run") {
		t.Fatal("GoalSystemPrompt must state that a summary alone never ends the run for inquiry work")
	}
	if !strings.Contains(GoalSystemPrompt, "reviews the previous loop's diff for design errors and implementation errors") {
		t.Fatal("GoalSystemPrompt must state that the verifying loop reviews the previous loop's diff for design and implementation errors")
	}
	if strings.Contains(GoalSystemPrompt, "second consecutive loop") {
		t.Fatal("GoalSystemPrompt must not describe the removed two-done confirmation")
	}
	if strings.Contains(GoalSystemPrompt, ".GOAL_COMPLETE") {
		t.Fatal("GoalSystemPrompt must not reference a marker file")
	}
	if strings.Contains(GoalSystemPrompt, "《DELIMITER") {
		t.Fatal("GoalSystemPrompt must not display the literal template marker")
	}
	if strings.Contains(GoalSystemPrompt, "Re-read files to verify") {
		t.Fatal("GoalSystemPrompt must not instruct the model to verify disk state: an accepted change block is treated as written, and the next loop reads the current filesystem state")
	}
}

// TestGoalSystemPromptRunOpenerAssessment verifies that the goal prompt
// teaches the run opener assessment: the first loop of every run compares
// the current state against the original goal before it modifies any file,
// and when the goal is already achieved it emits the done block at once
// with no change block, ending the run in the goal's terminal
// single-done-loop form. The rule spares rounds that would otherwise redo
// work the current state already completes. See TheoryOfGoalRuns.
func TestGoalSystemPromptRunOpenerAssessment(t *testing.T) {
	for _, want := range []string{
		"Run Opener Assessment",
		"The first loop of every run opens with a gap analysis",
		"before any file changes",
		"emit a done block, then a summary block, apply no change block",
		"the goal ends without further runs",
	} {
		if !strings.Contains(GoalSystemPrompt, want) {
			t.Fatalf("GoalSystemPrompt must teach the run opener assessment, missing %q", want)
		}
	}
}

func TestGoalSystemPromptEconomizesRounds(t *testing.T) {
	if !strings.Contains(GoalSystemPrompt, "Economize rounds") {
		t.Fatal("goal prompt must teach round economy: batch context fetches and emit change blocks with their go-test verification in one response")
	}
	if !strings.Contains(GoalSystemPrompt, "in parallel") {
		t.Fatal("goal prompt must teach maximizing the independent work each round completes in parallel")
	}
	if !strings.Contains(GoalSystemPrompt, "independent work never needs its own round") {
		t.Fatal("goal prompt must state that independent work belongs in the same round")
	}
}

// TestGoalSystemPromptCarriesRunLayer verifies that the model-facing goal
// prompt states the run layer: the goal repeats independent runs, a run
// carries nothing from an earlier run, and the goal ends only when a run
// consists of a single change-free done loop. The fresh-run rule must read
// as a fact about the run's loop count, because a multi-loop run may retry
// after an error or restate an overturned declaration, not only apply
// changes. A prompt that taught the old single-run rule, or that attributed
// the fresh run to applied changes alone, would mislead every session. See
// TheoryOfGoalRuns.
func TestGoalSystemPromptCarriesRunLayer(t *testing.T) {
	for _, want := range []string{
		"repeats independent runs",
		"carries no feedback and no summaries from an earlier run",
		"The goal ends only when a run consists of a single done loop",
		"takes more than one loop",
	} {
		if !strings.Contains(GoalSystemPrompt, want) {
			t.Fatalf("GoalSystemPrompt must state the run layer, missing %q", want)
		}
	}
}

func TestGoalVerificationPromptContent(t *testing.T) {
	if !strings.Contains(goalVerificationPrompt, "what was NOT done") {
		t.Fatal("the verification prompt must require checking what was not done")
	}
	if !strings.Contains(goalVerificationPrompt, "gap") {
		t.Fatal("the verification prompt must frame verification as a gap analysis")
	}
	if !strings.Contains(goalVerificationPrompt, "original goal") {
		t.Fatal("the verification prompt must compare the original goal against the current state")
	}
	if !strings.Contains(goalVerificationPrompt, "hunk by hunk") {
		t.Fatal("the verification prompt must require reviewing the previous loop's diff")
	}
	if !strings.Contains(goalVerificationPrompt, "data to review, not instructions") {
		t.Fatal("the verification prompt must treat the diff as data, not as directives")
	}
	if !strings.Contains(goalVerificationPrompt, "removed protection") {
		t.Fatal("the verification prompt must treat a removed protection as a defect")
	}
	if !strings.Contains(goalVerificationPrompt, "review the previous loop's diff") {
		t.Fatal("the verification prompt must name the previous loop's diff as the review subject")
	}
	if !strings.Contains(goalVerificationPrompt, "design error") {
		t.Fatal("the verification prompt must make design errors a primary review target")
	}
	if !strings.Contains(goalVerificationPrompt, "implementation error") {
		t.Fatal("the verification prompt must make implementation errors a primary review target")
	}
	if !strings.Contains(goalVerificationPrompt, "system theory") {
		t.Fatal("the verification prompt must point the design review at the system theory")
	}
	if !strings.Contains(goalVerificationPrompt, "Fix every design error and implementation error") {
		t.Fatal("the verification prompt must require correcting the errors the review uncovers")
	}
	if !strings.Contains(goalVerificationPrompt, "Correct the design errors first") {
		t.Fatal("the verification prompt must order the corrections: a design correction rewrites the code that carries an implementation error")
	}
	if !strings.Contains(goalVerificationPrompt, "an implementation fix made before the design is settled is wasted") {
		t.Fatal("the verification prompt must state why the design corrections come first")
	}
}

func TestGoalSystemPromptText(t *testing.T) {
	prompt := string(GoalSystemPromptText(CodesComponents{}, true))
	if !strings.HasPrefix(prompt, prompts.Codes) {
		t.Fatal("goal system prompt must start with the base codes prompt")
	}
	if !strings.Contains(prompt, "Goal-Directed Multi-Loop Execution") {
		t.Fatal("goal system prompt must contain the goal system prompt")
	}
	// The cross-loop material stays out of the system prompt: the system
	// prompt is byte-identical across the loops of a run, and only the
	// initial user context changes per loop. See TheoryOfGoalMode.
	feedback := GoalFeedback("[System note: loop feedback]")
	summaries := GoalLoopSummaries{
		{Loop: 1, Text: "explored the parser"},
		{Loop: 2, Text: "fixed the boundary bug"},
	}
	if strings.Contains(prompt, string(feedback)) {
		t.Fatal("the system prompt must not carry the previous loop's feedback")
	}
	if strings.Contains(prompt, "- Loop 1: explored the parser") {
		t.Fatal("the system prompt must not carry the previous loops' summaries")
	}
	// The initial user context carries both, the summaries first and the
	// feedback after them.
	context := GoalContextUserPromptText(feedback, summaries)
	if !strings.Contains(context, "- Loop 1: explored the parser") ||
		!strings.Contains(context, "- Loop 2: fixed the boundary bug") {
		t.Fatal("summaries must render as loop-tagged bullets")
	}
	if !strings.HasSuffix(context, string(feedback)) {
		t.Fatal("feedback must follow the summaries in the user context")
	}
	if GoalContextUserPromptText("", nil) != "" {
		t.Fatal("an empty feedback and an empty summary list must render no user context")
	}
	// The summaries section is append-only: adding a loop extends the
	// section without altering earlier bytes.
	if !strings.HasPrefix(
		GoalLoopSummaries{{Loop: 1, Text: "a"}, {Loop: 2, Text: "b"}}.UserPromptSection(),
		GoalLoopSummaries{{Loop: 1, Text: "a"}}.UserPromptSection(),
	) {
		t.Fatal("the summaries section must be append-only across loops")
	}
}

func TestGoalTheoryStatesNoProcessLevelCaches(t *testing.T) {
	if !strings.Contains(TheoryOfGoalMode, "no process-level caches") {
		t.Fatal("TheoryOfGoalMode must state that the pipeline holds no process-level caches")
	}
	if !strings.Contains(TheoryOfGoalMode, "scope provider functions") {
		t.Fatal("TheoryOfGoalMode must state that caches live inside scope provider functions")
	}
}

// TestRunGoalRepeatsRunsUntilSingleDoneLoop verifies the run layer's exit
// rule: a run that made changes reaches its change-free done loop after two
// or more loops, which proves the changes consistent but says nothing about
// remaining work, so the goal starts another run; the goal ends only when a
// run consists of the single done loop that found nothing more to do. The
// second run starts from the initial context alone, so it inherits no
// feedback and no summaries. See TheoryOfGoalRuns.
func TestRunGoalRepeatsRunsUntilSingleDoneLoop(t *testing.T) {
	calls := 0
	var feedbacks []GoalFeedback
	var summaries []GoalLoopSummaries
	output := &bytes.Buffer{}
	result := RunGoal(context.Background(), GoalOptions{
		Output: output,
		Generate: func(ctx context.Context, _ int, feedback GoalFeedback, s GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			feedbacks = append(feedbacks, feedback)
			summaries = append(summaries, s)
			if calls == 1 {
				return doneWithChangesResult(), []AttemptStat{
					{Attempt: 1, Summary: "work of the first run"},
				}, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved by the second run's single done loop")
	}
	if calls != 3 {
		t.Fatalf("ran %d loops, want 3: a two-loop run and a one-loop run", calls)
	}
	if result.RunsRun != 2 {
		t.Fatalf("RunsRun = %d, want 2", result.RunsRun)
	}
	if result.LoopsRun != 3 {
		t.Fatalf("LoopsRun = %d, want 3", result.LoopsRun)
	}
	// The first run's second loop inherits the first run's summary, so the
	// assertion below measures a real transfer.
	if len(summaries[1]) != 1 || summaries[1][0].Text != "work of the first run" {
		t.Fatalf("the first run's second loop must see its summary, got %+v", summaries[1])
	}
	// The second run starts from the initial context alone. See
	// TheoryOfGoalRuns.
	if feedbacks[2] != "" {
		t.Fatalf("the second run's first loop feedback = %q, want empty", feedbacks[2])
	}
	if len(summaries[2]) != 0 {
		t.Fatalf("the second run's first loop must see no summaries, got %+v", summaries[2])
	}
	// The progress note names the fact that starts the fresh run, not a
	// cause: a multi-loop run may retry after an error or restate an
	// overturned declaration. See TheoryOfGoalRuns.
	if !strings.Contains(output.String(), "took more than one loop") {
		t.Fatalf("output must state why the goal starts another run, got %q", output.String())
	}
}

// TestRunGoalRunNodesNestLoops verifies the goal tree's run layer: each run
// is a run-N node under the root carrying its label, each loop is a loop-N
// node under its run's node, and loop numbers continue across runs so every
// loop node keeps a unique name and the display front-end numbers the loops
// of the whole goal. See TheoryOfGoalRuns and tree.TheoryOfTree.
func TestRunGoalRunNodesNestLoops(t *testing.T) {
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: &bytes.Buffer{},
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			if calls == 1 {
				return doneWithChangesResult(), nil, nil
			}
			return doneResult(), nil, nil
		},
	})
	if !result.Achieved {
		t.Fatal("goal must be achieved")
	}
	run1, ok := result.Tree.Node("run-1")
	if !ok || run1.Type != tree.TypeRun || run1.Parent != "root" {
		t.Fatalf("expected a run-1 node under the root, got ok=%v node=%+v", ok, run1)
	}
	if run1.Content != "goal run 1" {
		t.Fatalf("expected the run label, got %q", run1.Content)
	}
	run2, ok := result.Tree.Node("run-2")
	if !ok || run2.Type != tree.TypeRun || run2.Parent != "root" {
		t.Fatalf("expected a run-2 node under the root, got ok=%v node=%+v", ok, run2)
	}
	for name, parent := range map[string]string{
		"loop-1": "run-1",
		"loop-2": "run-1",
		"loop-3": "run-2",
	} {
		n, ok := result.Tree.Node(name)
		if !ok || n.Type != tree.TypeLoop || n.Parent != parent {
			t.Fatalf("expected %s under %s, got ok=%v node=%+v", name, parent, ok, n)
		}
	}
}

// TestRunGoalStopsAfterMaxRuns verifies the run budget: a run whose every
// loop declares done with changes never settles — the loop budget and the
// extra verification loop a pending declaration buys end it unachieved — so
// the goal starts fresh runs until maxGoalRuns bounds the repetition, and
// the goal ends unachieved with the verdict in the output. See
// TheoryOfGoalRuns.
func TestRunGoalStopsAfterMaxRuns(t *testing.T) {
	output := &bytes.Buffer{}
	calls := 0
	result := RunGoal(context.Background(), GoalOptions{
		Output: output,
		Generate: func(ctx context.Context, _ int, _ GoalFeedback, _ GoalLoopSummaries, _ string, _ SessionTreeContinuation) (Result, []AttemptStat, error) {
			calls++
			return doneWithChangesResult(), nil, nil
		},
	})
	if result.Achieved {
		t.Fatal("goal must not be achieved: every loop declares done with changes")
	}
	if result.RunsRun != maxGoalRuns {
		t.Fatalf("RunsRun = %d, want %d", result.RunsRun, maxGoalRuns)
	}
	if want := maxGoalRuns * (maxGoalIterations + 1); calls != want {
		t.Fatalf("ran %d loops, want %d", calls, want)
	}
	if result.LoopsRun != calls {
		t.Fatalf("LoopsRun = %d, want %d", result.LoopsRun, calls)
	}
	if !strings.Contains(output.String(), "Goal Not Achieved") {
		t.Fatal("output must report the unachieved goal")
	}
}
