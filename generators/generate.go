package generators

import (
	"context"

	"github.com/reusee/tai/logs"
)

const TheoryOfGenerateRetry = `
The generate phase makes one generator.Generate call and holds no retry loop
of its own: retrying a transient failure belongs to the generator
implementation, which wraps its API call in Retrier.Do (see TheoryOfRetry).
One retry mechanism therefore serves every provider, and a provider that
exhausts its retries reports a failure the phase passes on unchanged.

When the generator fails, the phase returns the input state so that callers
like pipeline.Run can pass a valid state to OnPhaseError. When the generator
produced partial output before the error, the phase returns that state
instead, so the caller can detect the content increase and trigger a retry
with summarization.

Generators must preserve partial state in their return value when AppendContent
fails during streaming: the state returned with the error must include all
content appended before the failure, so the content increase is visible to
BuildGenerate and the pipeline loop can retry with feedback. OpenAI.Generate
preserves partial state because the streaming loop assigns the AppendContent
return value to the attempt state before the error check. Gemini.Generate
must do the same by returning newState (which accumulates streamed content)
instead of ret (the pre-attempt state) from the Retrier.Do closure's error
paths.
`

// BuildGenerate builds the generate phase for a generator. It lives in the
// generators package — next to Generator, State, and the retry machinery —
// because every consumer of the phase chain (the pipeline loop, records'
// analysis pass) already depends on generators.
type BuildGenerate func(generator Generator, options *GenerateOptions) PhaseBuilder

func (Module) BuildGenerate(logger logs.Logger) BuildGenerate {
	return func(generator Generator, options *GenerateOptions) PhaseBuilder {
		return func(cont Phase) Phase {
			return func(ctx context.Context, state State) (Phase, State, error) {

				// The state is the generation base: roll the file store
				// bound to it back to the state's version. A retry that
				// reuses an earlier state therefore also discards every
				// change applied after that state.
				// See changes.TheoryOfFileStoreBinding.
				rollbackBoundFileStore(state)

				state0 := state
				spec := generator.Spec()

				logger.InfoContext(ctx, "generate phase start",
					"generator", spec.Name,
					"model", spec.Model,
					"content_count", CountContents(state),
				)

				newState, err := generator.Generate(ctx, state, options)
				if err != nil {
					// If the generator produced partial output before the
					// error, return that state so the caller (pipeline.Run)
					// can detect the content increase and trigger a retry
					// with summarization. Otherwise return the input state
					// (not nil) so callers like pipeline.Run can pass a
					// valid state to OnPhaseError. See TheoryOfGenerateRetry.
					if newState != nil && CountContents(newState) > CountContents(state) {
						logger.WarnContext(ctx, "generate phase returns partial state",
							"model", spec.Model,
							"content_count", CountContents(newState),
							"error", err,
						)
						return nil, newState, err
					}
					logger.WarnContext(ctx, "generate phase failed",
						"model", spec.Model,
						"error", err,
					)
					return nil, state, err
				}

				logger.InfoContext(ctx, "generate phase done",
					"model", spec.Model,
					"content_count", CountContents(newState),
				)
				return cont, RedoCheckpoint{
					upstream:  newState,
					State0:    state0,
					Generator: generator,
				}, nil

			}
		}
	}
}

// rollbackBoundFileStore rolls the file store bound to state back to the
// state's version: generating from a state discards every change applied
// after that state, so a retry that reuses an earlier state leaves no
// pending change behind. The state is searched through its wrapper chain;
// a state without a binding is left as it is. See
// changes.TheoryOfFileStoreBinding.
func rollbackBoundFileStore(state State) {
	for state != nil {
		if r, ok := state.(interface{ Rollback() }); ok {
			r.Rollback()
			return
		}
		state = state.Unwrap()
	}
}
