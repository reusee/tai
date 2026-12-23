package memories

import (
	"context"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/modes"
)

type mockGenerator struct{}

func (mockGenerator) Spec() generators.Spec { return generators.Spec{} }

func (mockGenerator) CountTokens(string) (int, error) { return 0, nil }

func (mockGenerator) Generate(context.Context, generators.State, *generators.GenerateOptions) (generators.State, error) {
	return nil, nil
}

func TestParseMemoryUpdate(t *testing.T) {
	cases := []struct {
		name    string
		text    string
		adds    []string
		deletes []string
	}{
		{
			name: "first block is memory",
			text: "《龘靐 memory\n<memory>\n  <memory-item>user likes Go</memory-item>\n</memory>\n龘靐\n",
			adds: []string{"user likes Go"},
		},
		{
			name: "no memory block",
			text: "《龘靐 continue\ncontinue content\n龘靐\n",
		},
		{
			name: "skips non-memory blocks",
			text: "《龘靐 continue\ncontinue content\n龘靐\n" +
				"《齉爩 memory\n<memory>\n  <memory-item>user likes Go</memory-item>\n</memory>\n齉爩\n",
			adds: []string{"user likes Go"},
		},
		{
			name: "skips unclosed blocks",
			text: "《龘靐 finish\nSome summary.\n《齉爩 memory\n<memory>\n  <memory-item>user likes Go</memory-item>\n</memory>\n齉爩\n",
			adds: []string{"user likes Go"},
		},
		{
			name: "multiple non-memory blocks",
			text: "《龘靐 summary\nsummary text\n龘靐\n" +
				"《齉爩 continue\ncontinue content\n齉爩\n" +
				"《麤黿 memory\n<memory>\n  <memory-item>item1</memory-item>\n  <memory-item>item2</memory-item>\n</memory>\n麤黿\n",
			adds: []string{"item1", "item2"},
		},
		{
			name:    "adds and deletes",
			text:    "《龘靐 memory\n<memory>\n  <memory-item>user likes Go</memory-item>\n  <memory-delete>user knows Python</memory-delete>\n</memory>\n龘靐\n",
			adds:    []string{"user likes Go"},
			deletes: []string{"user knows Python"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			update, err := parseMemoryUpdate(tc.text)
			if err != nil {
				t.Fatal(err)
			}
			if len(update.Adds) != len(tc.adds) || len(update.Deletes) != len(tc.deletes) {
				t.Fatalf("got adds %v deletes %v, want adds %v deletes %v",
					update.Adds, update.Deletes, tc.adds, tc.deletes)
			}
			for i, want := range tc.adds {
				if update.Adds[i] != want {
					t.Fatalf("adds[%d] = %q, want %q", i, update.Adds[i], want)
				}
			}
			for i, want := range tc.deletes {
				if update.Deletes[i] != want {
					t.Fatalf("deletes[%d] = %q, want %q", i, update.Deletes[i], want)
				}
			}
		})
	}
}

func TestParseMemoryUpdateCombinesMemoryBlocks(t *testing.T) {
	text := "《龘靐 memory\n<memory><memory-item>first</memory-item></memory>\n龘靐\n" +
		"《齉爩 memory\n<memory><memory-item>second</memory-item><memory-delete>old</memory-delete></memory>\n齉爩\n"
	update, err := parseMemoryUpdate(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(update.Adds) != 2 || update.Adds[0] != "first" || update.Adds[1] != "second" {
		t.Fatalf("adds = %v, want [first second]", update.Adds)
	}
	if len(update.Deletes) != 1 || update.Deletes[0] != "old" {
		t.Fatalf("deletes = %v, want [old]", update.Deletes)
	}
}

func TestParsePseudoCallItems(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		expected []string
	}{
		{
			name:     "standard format with items keyword and colon",
			text:     `update_user_profile(items: ["user likes Go", "user knows Python"])`,
			expected: []string{"user likes Go", "user knows Python"},
		},
		{
			name:     "assignment operator instead of colon",
			text:     `update_user_profile(items=["user likes Go"])`,
			expected: []string{"user likes Go"},
		},
		{
			name:     "single quotes",
			text:     `update_user_profile(items=['user likes Go'])`,
			expected: []string{"user likes Go"},
		},
		{
			name:     "without items keyword",
			text:     `update_user_profile(["user likes Go"])`,
			expected: []string{"user likes Go"},
		},
		{
			name:     "array terminator inside quotes",
			text:     `update_user_profile(items=["user writes ]) in examples", 'user uses [Linux]'])`,
			expected: []string{"user writes ]) in examples", "user uses [Linux]"},
		},
		{
			name:     "no pseudo-call",
			text:     "regular text without any pseudo-call",
			expected: nil,
		},
		{
			name:     "multiple pseudo-calls",
			text:     `update_user_profile(items=["item1"]) and update_user_profile(items=["item2"])`,
			expected: []string{"item1", "item2"},
		},
		{
			name:     "mixed quotes",
			text:     `update_user_profile(items=["double quoted", 'single quoted'])`,
			expected: []string{"double quoted", "single quoted"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parsePseudoCallItems(tt.text)
			if len(got) != len(tt.expected) {
				t.Fatalf("expected %d items, got %d: %v", len(tt.expected), len(got), got)
			}
			for i, expected := range tt.expected {
				if got[i] != expected {
					t.Errorf("item %d: expected %q, got %q", i, expected, got[i])
				}
			}
		})
	}
}

func TestParsePseudoCallDeletes(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		expected []string
	}{
		{
			name:     "standard format with items keyword and colon",
			text:     `delete_user_profile(items: ["stale item", "wrong fact"])`,
			expected: []string{"stale item", "wrong fact"},
		},
		{
			name:     "assignment operator instead of colon",
			text:     `delete_user_profile(items=["stale item"])`,
			expected: []string{"stale item"},
		},
		{
			name:     "single quotes",
			text:     `delete_user_profile(items=['stale item'])`,
			expected: []string{"stale item"},
		},
		{
			name:     "without items keyword",
			text:     `delete_user_profile(["stale item"])`,
			expected: []string{"stale item"},
		},
		{
			name:     "array terminator inside quotes",
			text:     `delete_user_profile(items=["remove ]) marker", 'drop [ stale ]'])`,
			expected: []string{"remove ]) marker", "drop [ stale ]"},
		},
		{
			name:     "update call is not a delete call",
			text:     `update_user_profile(items=["user likes Go"])`,
			expected: nil,
		},
		{
			name:     "no pseudo-call",
			text:     "regular text without any pseudo-call",
			expected: nil,
		},
		{
			name:     "multiple delete pseudo-calls",
			text:     `delete_user_profile(items=["item1"]) and delete_user_profile(items=["item2"])`,
			expected: []string{"item1", "item2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parsePseudoCallDeletes(tt.text)
			if len(got) != len(tt.expected) {
				t.Fatalf("expected %d items, got %d: %v", len(tt.expected), len(got), got)
			}
			for i, expected := range tt.expected {
				if got[i] != expected {
					t.Errorf("item %d: expected %q, got %q", i, expected, got[i])
				}
			}
		})
	}
}

func TestUpdateMemoryFromBlockCombinesBlockAndPseudoCall(t *testing.T) {
	var appended *MemoryEntry
	currentMemory := func() (*MemoryEntry, error) {
		return nil, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		appended = &MemoryEntry{Model: model, Items: update(nil)}
		return nil
	}

	text := "《龘靐 memory\n<memory>\n  <memory-item>from block</memory-item>\n</memory>\n龘靐\n" +
		"update_user_profile(items=['from pseudo-call'])"

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()
	err := updateFn("test-model", text)
	if err != nil {
		t.Fatal(err)
	}
	if appended == nil {
		t.Fatal("expected memory entry to be appended")
	}
	if len(appended.Items) != 2 {
		t.Fatalf("expected 2 items, got %d: %v", len(appended.Items), appended.Items)
	}
	if appended.Items[0] != "from block" || appended.Items[1] != "from pseudo-call" {
		t.Fatalf("unexpected items: %v", appended.Items)
	}
}

func TestUpdateMemoryFromBlockDeduplicates(t *testing.T) {
	var appended *MemoryEntry
	currentMemory := func() (*MemoryEntry, error) {
		return nil, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		appended = &MemoryEntry{Model: model, Items: update(nil)}
		return nil
	}

	text := "《龘靐 memory\n<memory>\n  <memory-item>duplicate</memory-item>\n</memory>\n龘靐\n" +
		"update_user_profile(items=['duplicate'])"

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()
	err := updateFn("test-model", text)
	if err != nil {
		t.Fatal(err)
	}
	if appended == nil {
		t.Fatal("expected memory entry to be appended")
	}
	if len(appended.Items) != 1 {
		t.Fatalf("expected 1 deduplicated item, got %d: %v", len(appended.Items), appended.Items)
	}
}

func TestMergeMemoryItemsOrder(t *testing.T) {
	// The additions-first order is a documented contract: additions come
	// first with the surviving current items following, so the newest
	// learning reads at the top of the profile. See TheoryOfMemory.
	current := []string{"a", "c"}
	update := memoryUpdate{Adds: []string{"b"}}
	got := mergeMemoryItems(current, update)
	want := []string{"b", "a", "c"}
	if len(got) != len(want) {
		t.Fatalf("mergeMemoryItems order: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("mergeMemoryItems order: got %v, want %v", got, want)
		}
	}
}

func TestMergeMemoryItemsDeduplicatesAdds(t *testing.T) {
	got := mergeMemoryItems([]string{"old"}, memoryUpdate{
		Adds: []string{"new", "new", "old"},
	})
	want := []string{"new", "old"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestUpdateMemoryFromBlockWithPseudoCallOnly(t *testing.T) {
	var appended *MemoryEntry
	currentMemory := func() (*MemoryEntry, error) {
		return nil, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		appended = &MemoryEntry{Model: model, Items: update(nil)}
		return nil
	}

	text := `I'll remember that. update_user_profile(items=["user likes Go"])`

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()
	err := updateFn("test-model", text)
	if err != nil {
		t.Fatal(err)
	}
	if appended == nil {
		t.Fatal("expected memory entry to be appended")
	}
	if len(appended.Items) != 1 {
		t.Fatalf("expected 1 item from pseudo-call, got %d: %v", len(appended.Items), appended.Items)
	}
	if appended.Items[0] != "user likes Go" {
		t.Fatalf("expected 'user likes Go', got %q", appended.Items[0])
	}
}

func TestUpdateMemoryFromBlockDeletesItems(t *testing.T) {
	var appended *MemoryEntry
	currentItems := []string{"user likes Go", "user knows Python", "stale item"}
	currentMemory := func() (*MemoryEntry, error) {
		return &MemoryEntry{
			Model: "test-model",
			Items: currentItems,
		}, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		appended = &MemoryEntry{Model: model, Items: update(currentItems)}
		return nil
	}

	text := "《龘靐 memory\n<memory>\n  <memory-item>user likes Go</memory-item>\n  <memory-delete>stale item</memory-delete>\n</memory>\n龘靐\n"

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()
	err := updateFn("test-model", text)
	if err != nil {
		t.Fatal(err)
	}
	if appended == nil {
		t.Fatal("expected memory entry to be appended")
	}
	if len(appended.Items) != 2 {
		t.Fatalf("expected 2 items after deletion, got %d: %v", len(appended.Items), appended.Items)
	}
	if appended.Items[0] != "user likes Go" || appended.Items[1] != "user knows Python" {
		t.Fatalf("unexpected items: %v", appended.Items)
	}
}

func TestUpdateMemoryFromBlockDeleteWinsOverAdd(t *testing.T) {
	var appended *MemoryEntry
	currentMemory := func() (*MemoryEntry, error) {
		return nil, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		appended = &MemoryEntry{Model: model, Items: update(nil)}
		return nil
	}

	text := "《龘靐 memory\n<memory>\n  <memory-item>item</memory-item>\n  <memory-delete>item</memory-delete>\n</memory>\n龘靐\n"

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()
	err := updateFn("test-model", text)
	if err != nil {
		t.Fatal(err)
	}
	if appended == nil {
		t.Fatal("expected memory entry to be appended")
	}
	if len(appended.Items) != 0 {
		t.Fatalf("expected deletion to win over addition, got %v", appended.Items)
	}
}

func TestUpdateMemoryFromBlockKeepsConcurrentAdditions(t *testing.T) {
	var appended []*MemoryEntry
	var currentItems []string
	currentMemory := func() (*MemoryEntry, error) {
		return &MemoryEntry{Model: "test-model", Items: currentItems}, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		currentItems = update(currentItems)
		appended = append(appended, &MemoryEntry{Model: model, Items: currentItems})
		return nil
	}

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()

	textA := "《龘靐 memory\n<memory>\n  <memory-item>A</memory-item>\n</memory>\n龘靐\n"
	textB := "《龘靐 memory\n<memory>\n  <memory-item>B</memory-item>\n</memory>\n龘靐\n"
	if err := updateFn("test-model", textA); err != nil {
		t.Fatal(err)
	}
	if err := updateFn("test-model", textB); err != nil {
		t.Fatal(err)
	}
	if len(appended) != 2 {
		t.Fatalf("expected 2 appended entries, got %d", len(appended))
	}
	latest := appended[len(appended)-1]
	foundA, foundB := false, false
	for _, item := range latest.Items {
		foundA = foundA || item == "A"
		foundB = foundB || item == "B"
	}
	if !foundA || !foundB {
		t.Fatalf("latest profile lost a concurrent addition: %v", latest.Items)
	}
}

func TestUpdateMemoryFromBlockDeleteOnlyPersistsEntry(t *testing.T) {
	var appended *MemoryEntry
	currentItems := []string{"stale item"}
	currentMemory := func() (*MemoryEntry, error) {
		return &MemoryEntry{Model: "test-model", Items: currentItems}, nil
	}
	appendMemory := func(model string, update func(currentItems []string) []string) error {
		appended = &MemoryEntry{Model: model, Items: update(currentItems)}
		return nil
	}

	text := `That fact is outdated. delete_user_profile(items=["stale item"])`

	updateFn := dscope.New(
		modes.ForTest(t),
		new(Module),
	).Fork(
		func() generators.GetDefaultGenerator {
			return func() (generators.Generator, error) {
				return mockGenerator{}, nil
			}
		},
		func() CurrentMemory { return currentMemory },
		func() AppendMemory { return appendMemory },
	).Get[UpdateMemoryFromBlock]()
	err := updateFn("test-model", text)
	if err != nil {
		t.Fatal(err)
	}
	if appended == nil {
		t.Fatal("expected a deletion-only round to persist an entry")
	}
	if len(appended.Items) != 0 {
		t.Fatalf("expected 0 items after deleting the only item, got %v", appended.Items)
	}
}
