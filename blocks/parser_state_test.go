package blocks

import (
	"iter"
	"slices"
	"testing"

	"github.com/reusee/tai/generators"
)

// mockState is a minimal immutable State implementation for testing
// ParserState. Each AppendContent returns a new instance, mirroring the
// immutability that generators.TheoryOfStateImmutability requires.
type mockState struct {
	systemPrompt string
	contents     []*generators.Content
}

func (m *mockState) Contents() iter.Seq[*generators.Content] {
	return func(yield func(*generators.Content) bool) {
		for _, c := range m.contents {
			if !yield(c) {
				return
			}
		}
	}
}

func (m *mockState) AppendContent(content *generators.Content) (generators.State, error) {
	return &mockState{
		systemPrompt: m.systemPrompt,
		contents:     append(slices.Clone(m.contents), content),
	}, nil
}

func (m *mockState) SystemPrompt() string {
	return m.systemPrompt
}

func (m *mockState) Functions() iter.Seq[*generators.Function] {
	return func(yield func(*generators.Function) bool) {}
}

func (m *mockState) Flush() (generators.State, error) {
	return m, nil
}

func (m *mockState) Unwrap() generators.State {
	return nil
}

// TestMockStateAppendIsImmutable verifies that AppendContent returns a new
// state and leaves the receiver unchanged, so a test using the mock sees
// the same snapshot semantics as the production states. See
// generators.TheoryOfStateImmutability.
func TestMockStateAppendIsImmutable(t *testing.T) {
	base := &mockState{systemPrompt: "system prompt"}
	derived, err := base.AppendContent(&generators.Content{
		Role:  generators.RoleModel,
		Parts: []generators.Part{generators.Text("hello")},
	})
	if err != nil {
		t.Fatal(err)
	}
	count := func(s generators.State) (n int) {
		for range s.Contents() {
			n++
		}
		return n
	}
	if n := count(base); n != 0 {
		t.Fatalf("AppendContent mutated the receiver: base holds %d contents", n)
	}
	if n := count(derived); n != 1 {
		t.Fatalf("derived state holds %d contents, want 1", n)
	}
}

func TestParserStateStreamParsing(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	// Fragment 1: prose only, no block marker
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("I'll fix the issue.\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 0 {
		t.Fatalf("expected 0 blocks before any block marker, got %d", len(collectedBlocks))
	}

	// Fragment 2: opening marker and partial body (no end marker yet)
	newState, err = ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 0 {
		t.Fatalf("expected 0 blocks for incomplete block, got %d", len(collectedBlocks))
	}

	// Fragment 3: end marker completes the block
	newState, err = ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("龘靐\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "change" {
		t.Fatalf("expected kind change, got %s", collectedBlocks[0].Kind)
	}
	if collectedBlocks[0].Boundary != "龘靐" {
		t.Fatalf("expected boundary 龘靐, got %s", collectedBlocks[0].Boundary)
	}
}

func TestParserStateLenientFullStopStreaming(t *testing.T) {
	var got []Block
	var state generators.State = NewParserState(
		generators.NewPrompts("", nil),
		func(block Block) error {
			got = append(got, block)
			return nil
		},
	)
	var err error
	state, err = state.AppendContent(&generators.Content{
		Role: generators.RoleModel,
		Parts: []generators.Part{
			generators.Text("prose。《龃龉 change:?op=MODIFY\nbody"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("unexpected blocks before the closing marker: %+v", got)
	}
	state, err = state.AppendContent(&generators.Content{
		Role: generators.RoleModel,
		Parts: []generators.Part{
			generators.Text("\n龃龉\n"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("blocks = %+v", got)
	}
	if got[0].Kind != "change" || got[0].Body != "body" {
		t.Fatalf("block = %+v", got[0])
	}
	state, err = state.Flush()
	if err != nil {
		t.Fatal(err)
	}
	if errs := state.(*ParserState).ParseErrors(); len(errs) > 0 {
		t.Fatalf("parse errors = %v", errs)
	}
}

func TestParserStateMultipleBlocks(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n《齉爩 change:?op=DELETE&target=Bar&file-path=%2Ftest.go\n齉爩\n《麤黿 summary\n- Done.\n麤黿\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 3 {
		t.Fatalf("expected 3 blocks, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "change" || collectedBlocks[0].Boundary != "龘靐" {
		t.Fatalf("unexpected first block: %+v", collectedBlocks[0])
	}
	if collectedBlocks[1].Kind != "change" || collectedBlocks[1].Boundary != "齉爩" {
		t.Fatalf("unexpected second block: %+v", collectedBlocks[1])
	}
	if collectedBlocks[2].Kind != "summary" || collectedBlocks[2].Boundary != "麤黿" {
		t.Fatalf("unexpected third block: %+v", collectedBlocks[2])
	}
}

func TestParserStateBareKindBlock(t *testing.T) {
	// A block whose opening marker carries a bare kind — 《DELIMITER
	// kind — is parsed with that kind during streaming, matching the
	// XML opening tag form. See TheoryOfBareKinds.
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 summary\n- done\n龘靐\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "summary" {
		t.Fatalf("expected kind summary, got %s", collectedBlocks[0].Kind)
	}
	if collectedBlocks[0].Body != "- done" {
		t.Fatalf("expected body '- done', got %q", collectedBlocks[0].Body)
	}
}

func TestParserStateUnwrapAndPassthrough(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	state := NewParserState(upstream)

	if state.Unwrap() != upstream {
		t.Fatal("Unwrap should return the upstream state")
	}
	if state.SystemPrompt() != "system prompt" {
		t.Fatalf("SystemPrompt should be %q, got %q", "system prompt", state.SystemPrompt())
	}
}

func TestParserStateIgnoresUserRole(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	// User role content should not be parsed for blocks
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleUser,
		Parts: []generators.Part{generators.Text("《龘靐 change(op=\"MODIFY\", target=\"Foo\", file-path=\"/test.go\")\nfunc Foo() {}\n龘靐\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 0 {
		t.Fatalf("user role content should not produce blocks, got %d", len(collectedBlocks))
	}
}

func TestParserStateIgnoresThoughts(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	// A Thought part containing complete block markers must not produce
	// a block, because thoughts are model reasoning, not block output.
	content := &generators.Content{
		Role: generators.RoleAssistant,
		Parts: []generators.Part{
			generators.Thought("《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n"),
		},
	}
	newState, err := ps.AppendContent(content)
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 0 {
		t.Fatalf("expected 0 blocks from thought part, got %d", len(collectedBlocks))
	}
	if pending := ps.PendingText(); pending != "" {
		t.Fatalf("expected empty buffer, got %q", pending)
	}

	// A Text part following a Thought part must still be parsed normally,
	// and the Thought's block markers must not combine with the Text.
	content2 := &generators.Content{
		Role: generators.RoleAssistant,
		Parts: []generators.Part{
			generators.Thought("《齉爩 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nbody\n齉爩\n"),
			generators.Text("《麤黿 change:?op=MODIFY&target=Bar&file-path=%2Ftest.go\nfunc Bar() {}\n麤黿\n"),
		},
	}
	newState, err = ps.AppendContent(content2)
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block from text part, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "change" || collectedBlocks[0].Boundary != "麤黿" {
		t.Fatalf("unexpected block: kind=%s boundary=%s", collectedBlocks[0].Kind, collectedBlocks[0].Boundary)
	}
}

func TestParserStatePendingText(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	// Append incomplete block
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("prose before\n《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nbody")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	pending := ps.PendingText()
	if pending == "" {
		t.Fatal("PendingText should not be empty for incomplete block")
	}
	if !contains(pending, "《龘靐") {
		t.Fatalf("PendingText should contain the opening marker: %q", pending)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsStr(s, substr))
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestParserStateNonMatchingEndInBodyThenMatchingEnd(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nbody line 1\n齉爩\nbody line 2\n龘靐\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "change" || collectedBlocks[0].Boundary != "龘靐" {
		t.Fatalf("unexpected block: kind=%s boundary=%s", collectedBlocks[0].Kind, collectedBlocks[0].Boundary)
	}
	if !contains(collectedBlocks[0].Body, "齉爩") {
		t.Fatalf("body should contain non-matching delimiter line as content: %q", collectedBlocks[0].Body)
	}
	if !contains(collectedBlocks[0].Body, "body line 1") || !contains(collectedBlocks[0].Body, "body line 2") {
		t.Fatalf("body should contain both body lines: %q", collectedBlocks[0].Body)
	}
}

func TestParserStateNestedBlocksSameDelimiter(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 change:?op=MODIFY&target=Outer&file-path=%2Fouter.go\n《龘靐 change:?op=MODIFY&target=Inner&file-path=%2Finner.go\nfunc Inner() {}\n龘靐\nfunc Outer() {}\n龘靐\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block (outer), got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Boundary != "龘靐" {
		t.Fatalf("expected boundary 龘靐, got %s", collectedBlocks[0].Boundary)
	}
	if !contains(collectedBlocks[0].Body, "func Inner() {}") {
		t.Fatalf("outer body should contain inner block body: %q", collectedBlocks[0].Body)
	}
	if !contains(collectedBlocks[0].Body, "func Outer() {}") {
		t.Fatalf("outer body should contain outer block body: %q", collectedBlocks[0].Body)
	}
	if !contains(collectedBlocks[0].Body, "《龘靐") {
		t.Fatalf("outer body should contain inner block opening marker: %q", collectedBlocks[0].Body)
	}
}

func TestParserStateFlushCollectsParseErrors(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("《龘靐 change(op=\"MODIFY\", target=\"Foo\", file-path=\"/test.go\")\nfunc Foo() {}\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 0 {
		t.Fatalf("expected 0 blocks before flush, got %d", len(collectedBlocks))
	}

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error for unclosed blocks, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
	}
	if parseErrors[0].BlockKind != "change" || parseErrors[0].Boundary != "龘靐" {
		t.Fatalf("expected parse error kind=change boundary=龘靐, got kind=%q boundary=%q", parseErrors[0].BlockKind, parseErrors[0].Boundary)
	}
}

func TestParserStateFlushCollectsInvalidDelimiter(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	ps := NewParserState(upstream, nil)

	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("《DELIM1 summary\n- done\nDELIM1\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error for an invalid delimiter, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
	}
	if parseErrors[0].BlockKind != "summary" || parseErrors[0].Boundary != "DELIM1" {
		t.Fatalf("expected kind=summary boundary=DELIM1, got kind=%q boundary=%q", parseErrors[0].BlockKind, parseErrors[0].Boundary)
	}
	if parseErrors[0].Reason == "" {
		t.Fatal("expected an invalid-delimiter reason")
	}
}

func TestParserStateFlushCollectsMalformedInvalidDelimiterHeader(t *testing.T) {
	for _, text := range []string{
		"《DELIM1 change:?op=MODIFY&target\nfunc Foo() {}\nDELIM1\n",
		"《DELIM1 change:?op=MODIFY&target\nfunc Foo() {}\n",
	} {
		upstream := &mockState{systemPrompt: "system prompt"}
		ps := NewParserState(upstream, nil)

		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)

		flushedState, err := ps.Flush()
		if err != nil {
			t.Fatal(err)
		}
		ps = flushedState.(*ParserState)

		if parseErrors := ps.ParseErrors(); len(parseErrors) != 1 {
			t.Fatalf("input %q: expected one parse error, got %v", text, parseErrors)
		}
	}
}

func TestParserStateFlushSkipsAmbiguousInvalidDelimiterOpenings(t *testing.T) {
	for _, text := range []string{
		"《some text\nordinary prose\n",
		"《DELIM1 summary\n- done\n",
	} {
		upstream := &mockState{systemPrompt: "system prompt"}
		ps := NewParserState(upstream, nil)

		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)

		flushedState, err := ps.Flush()
		if err != nil {
			t.Fatal(err)
		}
		ps = flushedState.(*ParserState)

		if parseErrors := ps.ParseErrors(); len(parseErrors) != 0 {
			t.Fatalf("input %q: expected no parse error, got %v", text, parseErrors)
		}
	}
}

func TestParserStateKnownKindsDisambiguateInvalidDelimiter(t *testing.T) {
	knownKinds := func(kind string) bool { return kind == "summary" }
	for _, tc := range []struct {
		text       string
		wantErrors int
	}{
		{text: "《DELIM1 summary\n- done\n", wantErrors: 1},
		{text: "《some text\nordinary prose\n", wantErrors: 0},
	} {
		upstream := &mockState{systemPrompt: "system prompt"}
		ps := NewParserStateWithKnownKinds(upstream, knownKinds)

		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(tc.text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		flushedState, err := newState.Flush()
		if err != nil {
			t.Fatal(err)
		}

		parseErrors := flushedState.(*ParserState).ParseErrors()
		if len(parseErrors) != tc.wantErrors {
			t.Fatalf("input %q: got %d parse errors, want %d: %v", tc.text, len(parseErrors), tc.wantErrors, parseErrors)
		}
	}
}

func TestParserStateFlushCollectsUnclosedInvalidDelimiterWithExplicitKind(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	ps := NewParserState(upstream, nil)

	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("《DELIM1 summary:\n- done\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatal(err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
	}
	if parseErrors[0].BlockKind != "summary" || parseErrors[0].Boundary != "DELIM1" {
		t.Fatalf("unexpected parse error: %+v", parseErrors[0])
	}
}

func TestParserStateFlushCollectsMisplacedOpening(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collected []Block
	ps := NewParserState(upstream, func(block Block) error {
		collected = append(collected, block)
		return nil
	})

	newState, err := ps.AppendContent(&generators.Content{
		Role: generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(
			"prose 《龘靐 summary\n- done\n龘靐\n《齉爩 change\nbody\n齉爩\n",
		)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error for a misplaced opening, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
	}
	if parseErrors[0].BlockKind != "summary" || parseErrors[0].Boundary != "龘靐" {
		t.Fatalf("expected kind=summary boundary=龘靐, got kind=%q boundary=%q", parseErrors[0].BlockKind, parseErrors[0].Boundary)
	}
	wantReason := "has an opening marker that is not at the start of a line; move it to a new line"
	if parseErrors[0].Reason != wantReason {
		t.Fatalf("expected reason %q, got %q", wantReason, parseErrors[0].Reason)
	}
	if len(collected) != 1 || collected[0].Kind != "change" {
		t.Fatalf("expected the later valid block to survive, got %+v", collected)
	}
}

func TestParserStateFlushSkipsAmbiguousMisplacedOpening(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collected []Block
	ps := NewParserState(upstream, func(block Block) error {
		collected = append(collected, block)
		return nil
	})

	newState, err := ps.AppendContent(&generators.Content{
		Role: generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(
			"prose 《龘靐 summary\nno closing\n《齉爩 change\nbody\n齉爩\n",
		)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatal(err)
	}
	ps = flushedState.(*ParserState)

	if parseErrors := ps.ParseErrors(); len(parseErrors) != 0 {
		t.Fatalf("expected ambiguous prose to produce no parse error, got %v", parseErrors)
	}
	if len(collected) != 1 || collected[0].Kind != "change" {
		t.Fatalf("expected the later valid block to survive, got %+v", collected)
	}
}

func TestParserStateFlushCollectsTruncatedOpeningLineParseError(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text("《龘靐 change(op=\"MODIFY\", target=\"Foo\", file-path=\"/test.go\")")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)
	if len(collectedBlocks) != 0 {
		t.Fatalf("expected 0 blocks before flush, got %d", len(collectedBlocks))
	}

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error for truncated opening line, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
	}
	if parseErrors[0].BlockKind != "change" || parseErrors[0].Boundary != "龘靐" {
		t.Fatalf("expected parse error kind=change boundary=龘靐, got kind=%q boundary=%q", parseErrors[0].BlockKind, parseErrors[0].Boundary)
	}
}

func TestParserStateFlushSucceedsWithCompleteBlocks(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block before flush, got %d", len(collectedBlocks))
	}

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush should succeed with no unclosed blocks, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	if pending := ps.PendingText(); pending != "" {
		t.Fatalf("expected empty pending text after flush, got %q", pending)
	}
}

func TestParserStateFlushCollectsMultipleParseErrors(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	ps := NewParserState(upstream)

	text := "《龘靐 change(op=\"MODIFY\", target=\"Foo\", file-path=\"/test.go\")\nfunc Foo() {}\n" +
		"《齉爩 change(op=\"DELETE\", target=\"Bar\", file-path=\"/test.go\")\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error for unclosed blocks, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 2 {
		t.Fatalf("expected 2 parse errors, got %d", len(parseErrors))
	}
	if parseErrors[0].Boundary != "龘靐" {
		t.Fatalf("expected first parse error boundary 龘靐, got %s", parseErrors[0].Boundary)
	}
	if parseErrors[1].Boundary != "齉爩" {
		t.Fatalf("expected second parse error boundary 齉爩, got %s", parseErrors[1].Boundary)
	}
}

func TestParserStateFlushHandlesCompleteBlocksAfterUnclosed(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 change(op=\"MODIFY\", target=\"Foo\", file-path=\"/test.go\")\nfunc Foo() {}\n" +
		"《齉爩 summary\nDone.\n齉爩\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 0 {
		t.Fatalf("expected 0 blocks before flush, got %d", len(collectedBlocks))
	}

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	if len(ps.ParseErrors()) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(ps.ParseErrors()))
	}
	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 handled block, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "summary" {
		t.Fatalf("expected summary block, got %s", collectedBlocks[0].Kind)
	}
}

func TestParserStateFlushCollectsParseErrorsAfterCompleteBlocks(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 summary\nDone.\n龘靐\n" +
		"《齉爩 change(op=\"MODIFY\", target=\"Foo\", file-path=\"/test.go\")\nfunc Foo() {}\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 complete block, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "summary" {
		t.Fatalf("expected summary block, got %s", collectedBlocks[0].Kind)
	}

	flushedState, err := ps.Flush()
	if err != nil {
		t.Fatalf("Flush must not return an error for unclosed blocks, got: %v", err)
	}
	ps = flushedState.(*ParserState)

	parseErrors := ps.ParseErrors()
	if len(parseErrors) != 1 {
		t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
	}
	if parseErrors[0].BlockKind != "change" || parseErrors[0].Boundary != "齉爩" {
		t.Fatalf("expected parse error kind=change boundary=齉爩, got kind=%q boundary=%q", parseErrors[0].BlockKind, parseErrors[0].Boundary)
	}
}

func TestParserStateEndMarkerNoTrailingNewline(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	var collectedBlocks []Block
	ps := NewParserState(upstream, func(block Block) error {
		collectedBlocks = append(collectedBlocks, block)
		return nil
	})

	text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if len(collectedBlocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(collectedBlocks))
	}
	if collectedBlocks[0].Kind != "change" || collectedBlocks[0].Boundary != "龘靐" {
		t.Fatalf("unexpected block: kind=%s boundary=%s", collectedBlocks[0].Kind, collectedBlocks[0].Boundary)
	}
	if !contains(collectedBlocks[0].Body, "func Foo() {}") {
		t.Fatalf("body should contain the code: %q", collectedBlocks[0].Body)
	}
	if contains(collectedBlocks[0].Body, "龘靐") {
		t.Fatalf("body should not contain the end marker: %q", collectedBlocks[0].Body)
	}

	if pending := ps.PendingText(); pending != "" {
		t.Fatalf("expected empty pending text, got %q", pending)
	}
}

type testHandlerError struct {
	msg string
}

func TestParserStateBlockHandler(t *testing.T) {
	t.Run("ReceivesBlocks", func(t *testing.T) {
		upstream := &mockState{systemPrompt: "system prompt"}
		var handledBlocks []Block
		ps := NewParserState(upstream, func(block Block) error {
			handledBlocks = append(handledBlocks, block)
			return nil
		})

		text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n"
		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)

		if len(handledBlocks) != 1 {
			t.Fatalf("expected 1 handled block, got %d", len(handledBlocks))
		}
		if handledBlocks[0].Kind != "change" {
			t.Fatalf("expected change block, got %s", handledBlocks[0].Kind)
		}
	})

	t.Run("ErrorStopsStreaming", func(t *testing.T) {
		upstream := &mockState{systemPrompt: "system prompt"}
		expectedErr := &testHandlerError{msg: "apply failed"}
		ps := NewParserState(upstream, func(block Block) error {
			if block.Kind == "change" {
				return expectedErr
			}
			return nil
		})

		text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n"
		_, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text)},
		})
		if err == nil {
			t.Fatal("expected error from handler")
		}
		if err != expectedErr {
			t.Fatalf("expected %v, got %v", expectedErr, err)
		}
	})

	t.Run("HandlerPropagatedToNewState", func(t *testing.T) {
		upstream := &mockState{systemPrompt: "system prompt"}
		var callCount int
		ps := NewParserState(upstream, func(block Block) error {
			callCount++
			return nil
		})

		text1 := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n"
		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text1)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)
		if callCount != 1 {
			t.Fatalf("expected 1 handler call, got %d", callCount)
		}

		text2 := "《齉爩 change:?op=MODIFY&target=Bar&file-path=%2Ftest.go\nfunc Bar() {}\n齉爩\n"
		newState, err = ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text2)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)
		if callCount != 2 {
			t.Fatalf("expected 2 handler calls, got %d", callCount)
		}
	})

	t.Run("HandlerNotCalledForUnclosedDuringFlush", func(t *testing.T) {
		upstream := &mockState{systemPrompt: "system prompt"}
		var handledBlocks []Block
		ps := NewParserState(upstream, func(block Block) error {
			handledBlocks = append(handledBlocks, block)
			return nil
		})

		text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n"
		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)

		if len(handledBlocks) != 0 {
			t.Fatalf("expected 0 handled blocks before flush, got %d", len(handledBlocks))
		}

		flushedState, err := ps.Flush()
		if err != nil {
			t.Fatalf("Flush must not return an error for unclosed blocks, got: %v", err)
		}
		ps = flushedState.(*ParserState)

		if len(handledBlocks) != 0 {
			t.Fatalf("expected 0 handled blocks after flush (unclosed block not applied), got %d", len(handledBlocks))
		}
		if len(ps.ParseErrors()) != 1 {
			t.Fatalf("expected 1 parse error, got %d", len(ps.ParseErrors()))
		}
	})

	t.Run("UnclosedBlockCollectedAsParseError", func(t *testing.T) {
		upstream := &mockState{systemPrompt: "system prompt"}
		ps := NewParserState(upstream, func(block Block) error {
			return nil
		})

		text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {\n\t// truncated"
		newState, err := ps.AppendContent(&generators.Content{
			Role:  generators.RoleAssistant,
			Parts: []generators.Part{generators.Text(text)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ps = newState.(*ParserState)

		flushedState, err := ps.Flush()
		if err != nil {
			t.Fatalf("Flush must not return an error for unclosed blocks, got: %v", err)
		}
		ps = flushedState.(*ParserState)

		parseErrors := ps.ParseErrors()
		if len(parseErrors) != 1 {
			t.Fatalf("expected 1 parse error, got %d", len(parseErrors))
		}
		if parseErrors[0].BlockKind != "change" || parseErrors[0].Boundary != "龘靐" {
			t.Fatalf("expected parse error kind=change boundary=龘靐, got kind=%q boundary=%q", parseErrors[0].BlockKind, parseErrors[0].Boundary)
		}
	})
}

func TestParserStateNoHandler(t *testing.T) {
	upstream := &mockState{systemPrompt: "system prompt"}
	ps := NewParserState(upstream)

	text := "《龘靐 change:?op=MODIFY&target=Foo&file-path=%2Ftest.go\nfunc Foo() {}\n龘靐\n"
	newState, err := ps.AppendContent(&generators.Content{
		Role:  generators.RoleAssistant,
		Parts: []generators.Part{generators.Text(text)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ps = newState.(*ParserState)

	if pending := ps.PendingText(); pending != "" {
		t.Fatalf("expected empty pending text after block parsed without handler, got %q", pending)
	}
}

func (e *testHandlerError) Error() string {
	return e.msg
}
