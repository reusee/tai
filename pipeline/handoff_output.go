package pipeline

import (
	"strings"

	"github.com/reusee/tai/components"
	"github.com/reusee/tai/generators"
)

// blockOutputText collects the text of the attempt's prefetched block
// computations as one string. A handoff decision measures the attempt
// output: the model's output together with this block-processing
// output, so a small model response whose blocks resolved to a large
// output still earns a handoff instead of a verbatim retry that wastes
// that work. The measurement puts each outcome back into its future,
// so a later consumer — the components on a path that still processes
// the blocks — receives the same outcome instead of blocking on a
// drained channel. See TheoryOfHandoff.
func blockOutputText(futures []components.PrefetchFuture) string {
	var texts []string
	for _, future := range futures {
		if future == nil {
			continue
		}
		outcome := future.Wait()
		future <- outcome
		if outcome.Err != nil {
			continue
		}
		for _, part := range outcome.Parts {
			if text, ok := part.(generators.Text); ok {
				texts = append(texts, string(text))
			}
		}
	}
	return strings.Join(texts, "\n")
}

// attemptOutputText is the attempt output of one attempt: the model's
// thoughts and body text since the attempt base, together with the
// output of the attempt's block processing. The loop's handoff
// decisions — the retry decisions, the synthesized completion summary,
// and the terminal disk-change and context-exceeded handoffs — take
// this text for their threshold and their handoff material.
// See TheoryOfHandoff.
func attemptOutputText(state generators.State, base int, futures []components.PrefetchFuture) string {
	text := ExtractIncompleteOutput(state, base)
	output := blockOutputText(futures)
	if output == "" {
		return text
	}
	if text == "" {
		return output
	}
	return text + "\n" + output
}

// handoffOutputText returns the attempt output for a terminal handoff
// path, or the empty string when no handoff request can run — no
// handoff is configured, or the first-attempt policy abandons the
// attempt — so the measurement never waits on prefetches whose output
// nothing consumes. See TheoryOfHandoff.
func (ls *loopState) handoffOutputText(state generators.State, attemptBase int, futures []components.PrefetchFuture) string {
	if ls.opts.Handoff == nil || ls.abortsOnFirstAttempt() {
		return ""
	}
	return attemptOutputText(state, attemptBase, futures)
}
