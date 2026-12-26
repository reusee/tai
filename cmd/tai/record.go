package main

import (
	"context"

	"github.com/reusee/tai/apps"
	"github.com/reusee/tai/modes"
	"github.com/reusee/tai/records"
)

const TheoryOfRecordCommand = `
The record subcommand exposes the self-improvement mechanism: it lists
recorded interaction sessions, renders a session transcript, and — with
-analyze — feeds the transcript to the configured model for improvement
analysis.

- tai record            -> list recent sessions
- tai record -session 5 -> show the full transcript of session 5
- tai record -analyze [-session 5] -> analyze session 5 (or the most
  recent session) with the model

Recording itself is on by default; every generation command (the
auto-detected default, ai, next) records through the unified generation
loop, and -no-record or the record config path set to false turns it off.
The record subcommand works regardless of whether recording is enabled,
because the interaction database is opened on every run.
See records.TheoryOfInteractionRecording.
`

var RecordCommand = apps.New("record",
	"Record interaction sessions and analyze them for self-improvement",
	func(
		output Output,
		sessionID records.SessionID,
		analyze records.Analyze,
		limit records.SessionLimit,
		runAnalysis records.RunAnalysis,
		showSession records.ShowSession,
		listSessions records.ListSessions,
	) apps.MainErr {
		ctx := context.Background()

		if bool(analyze) {
			if err := runAnalysis(ctx, int64(sessionID), output); err != nil {
				return err
			}
			return nil
		}

		if int64(sessionID) != 0 {
			if err := showSession(int64(sessionID), output); err != nil {
				return err
			}
			return nil
		}

		return listSessions(int(limit), output)
	},
	modes.ForProduction(),
	// TUI mode swaps the command-line output of the browsing modes for
	// the dedicated record browser. The browser renders no model output
	// and runs no generation, so the analysis mode withdraws the marker
	// and keeps the generation TUI. See TheoryOfRecordBrowser.
	func(analyze records.Analyze) RecordBrowserEnabled {
		return RecordBrowserEnabled(!bool(analyze))
	},
)
