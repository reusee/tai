package main

import (
	"context"
	"os"

	"github.com/reusee/tai/apps"
	"github.com/reusee/tai/debugs"
	"github.com/reusee/tai/gotools"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/pathutil"
	"github.com/reusee/tai/pipeline"
	"github.com/reusee/tai/pipeline/codetypes"
)

const TheoryOfGoModuleDefault = `
GoModuleCommand is the default command inside a Go module (see
TheoryOfCommandAutoDetection): it selects the Go parts provider
(gotools.PartsProvider), whose load-failure fallback serves the raw-file
context instead of failing (see gotools.TheoryOfGoLoadFallback), and
always runs goal mode (pipeline.GoalRun) — the goal's repeated independent
runs, its runs' goal loops, the done-block exit, and the feedback-and-summaries
transfer live in pipeline.TheoryOfGoalRuns and pipeline.TheoryOfGoalMode and
are not repeated here. The system prompt
is forked through pipeline.GoalSystemPromptText, which composes the codes
base prompt — introduced only when the task decision judges the session's
task a programming task (see pipeline.TheoryOfTaskDecision) — the goal
system prompt, and the component sections. The
-repl flag enables a REPL mode that taps the debugs infrastructure
without running generation, useful for interactive debugging.
`

var GoModuleCommand = apps.New("go_module", "",
	func(
		goalRun pipeline.GoalRun,
		output Output,
		tap debugs.Tap,
		repl Repl,
	) apps.MainErr {
		if bool(repl) {
			tap(context.Background(), "repl", map[string]any{})
			return nil
		}
		goalRun(context.Background(), output)
		return nil
	},
	modes.ForProduction(),
	func(
		provider gotools.PartsProvider,
	) codetypes.PartsProvider {
		return provider
	},
	func(
		comps pipeline.CodesComponents,
		feedback pipeline.GoalFeedback,
		summaries pipeline.GoalLoopSummaries,
		programmingTask pipeline.ProgrammingTask,
	) pipeline.SystemPrompt {
		return pipeline.GoalSystemPromptText(comps, feedback, summaries, programmingTask)
	},
)

type InGoModule bool

func (Module) InGoModule() InGoModule {
	dir, err := os.Getwd()
	if err != nil {
		return false
	}
	_, ok := pathutil.FindGoModuleRoot(dir)
	return InGoModule(ok)
}
