package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/reusee/dscope"
	"github.com/reusee/tai/records"
	"github.com/reusee/tai/taiui"
	"github.com/reusee/tai/tree"
)

func newRecordBrowserForTest(
	list records.ListSessionInfos,
	load records.LoadSessionTree,
	openSession int64,
	output *strings.Builder,
) *RecordBrowser {
	tabs := taiui.NewTabs(1)
	tabs.FocusTab(0)
	return &RecordBrowser{
		screen:         taiui.NewTerminalScreen(output, 80, 24),
		updateCh:       make(chan struct{}, 1),
		width:          80,
		height:         24,
		tabs:           tabs,
		listSessions:   list,
		loadTree:       load,
		openSession:    openSession,
		treePane:       newRecordTreePane(tabs, 80, 24),
		mouseReporting: true,
		// A no-match search by default; a test that exercises the
		// global search replaces it. See TheoryOfRecordBrowser.
		searchNodes: func(string) ([]records.RecordSearchMatch, error) {
			return nil, nil
		},
	}
}

// recordBrowserFixture builds a browser whose fake session set carries
// three records, most recent first: #3 and #2 replay a recorded tree, #1
// recorded no operations. The rows carry chat previews, #1 carries none.
// See TheoryOfRecordBrowser.
func recordBrowserFixture(t *testing.T, output *strings.Builder) (*RecordBrowser, *tree.Tree) {
	t.Helper()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "attempt-1", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 1"},
		tree.WriteOp{Parent: "attempt-1", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "make a plan"},
		tree.WriteOp{Parent: "attempt-1", Name: "model-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "line one\nline two\nline three"},
	)
	if err != nil {
		t.Fatal(err)
	}
	browser := newRecordBrowserForTest(
		func() ([]records.SessionInfo, error) {
			return []records.SessionInfo{
				{ID: 3, Command: "go_module", StartTime: "2026-01-03T03:04:05Z", Status: "success", OpCount: 3, Chat: "按照.todo的做"},
				{ID: 2, Command: "next", StartTime: "2026-01-02T03:04:05Z", Status: "success", OpCount: 3, Chat: "identify the next step"},
				{ID: 1, Command: "ai", StartTime: "2026-01-01T03:04:05Z", Status: "error", OpCount: 0},
			}, nil
		},
		func(id int64) (*tree.Tree, error) {
			if id == 1 {
				return nil, fmt.Errorf("session %d has no recorded operations", id)
			}
			return tr, nil
		},
		0,
		output,
	)
	return browser, tr
}

// TestRecordBrowserListsAndOpensRecords verifies the browser's two views:
// the list shows every record with its chat preview and opens the selected
// one, the open view renders the record's tree with the shared Tree tab
// rendering and states the record count and id at the title row's left
// side, and esc returns to the list. See TheoryOfRecordBrowser and
// TheoryOfTabTitleStatus.
func TestRecordBrowserListsAndOpensRecords(t *testing.T) {
	var out strings.Builder
	b, tr := recordBrowserFixture(t, &out)
	b.loadList()
	if b.err != "" {
		t.Fatal(b.err)
	}
	if len(b.infos) != 3 || b.selected != 0 {
		t.Fatalf("expected 3 records with the first selected, got %d selected %d", len(b.infos), b.selected)
	}
	b.render()
	rendered := out.String()
	for _, want := range []string{"go_module", "next", "ai", "count 3", "按照.todo的做", "identify the next step"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in the list view, got %q", want, rendered)
		}
	}
	if strings.Contains(rendered, "Record (") {
		t.Fatalf("the title's center must carry only the fixed name, got %q", rendered)
	}
	out.Reset()

	// Enter opens the selected record.
	b.handleKey("enter")
	if b.currentID != 3 {
		t.Fatalf("expected record 3 opened, got %d", b.currentID)
	}
	if b.treePane.treeView != tr {
		t.Fatal("expected the opened record's tree in the tree pane")
	}
	b.render()
	rendered = out.String()
	for _, want := range []string{"count 3 / id 3", "Record", "make a plan"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in the tree view, got %q", want, rendered)
		}
	}
	out.Reset()

	// Esc returns to the list.
	if quit := b.handleKey("esc"); quit {
		t.Fatal("esc must not quit the browser")
	}
	if b.currentID != 0 {
		t.Fatalf("expected the list view after esc, got record %d", b.currentID)
	}
	b.render()
	if !strings.Contains(out.String(), "go_module") {
		t.Fatalf("expected the record list after esc, got %q", out.String())
	}
}

// TestRecordBrowserListPress verifies the list's pointer contract: a
// single press selects the record under it without opening, and a second
// press at the same cell within the double-click window opens it, mapped
// through the same window the List renders with. See
// TheoryOfRecordBrowser.
func TestRecordBrowserListPress(t *testing.T) {
	var out strings.Builder
	b, _ := recordBrowserFixture(t, &out)
	b.loadList()
	box := b.listBox()
	// The second row holds record #2.
	b.listPress(box.Left+5, box.Top+1)
	if b.selected != 1 || b.currentID != 0 {
		t.Fatalf("expected the second record selected without opening, got selected %d current %d", b.selected, b.currentID)
	}
	b.listPress(box.Left+5, box.Top+1)
	if b.currentID != 2 {
		t.Fatalf("expected the double click to open record 2, got %d", b.currentID)
	}
	// A press outside the list's box is inert.
	b.backToList()
	b.listPress(box.Left+5, box.Bottom+5)
	if b.currentID != 0 || b.selected != 1 {
		t.Fatalf("a press outside the list must be inert, got selected %d current %d", b.selected, b.currentID)
	}
}

// TestRecordBrowserNavReturnsToList verifies the navigation bar: its
// drawn cells on the title row are the press target, and a press there
// returns an opened record to the list. See TheoryOfRecordBrowser.
func TestRecordBrowserNavReturnsToList(t *testing.T) {
	var out strings.Builder
	b, _ := recordBrowserFixture(t, &out)
	b.loadList()
	b.openRecord(2)
	if b.currentID != 2 {
		t.Fatalf("expected record 2 opened, got %d", b.currentID)
	}
	box := b.tabBox()
	x := box.Left + recordNavIndent + 3
	if !b.navHit(x, box.Top) {
		t.Fatal("expected the navigation bar's cells to be a hit")
	}
	if b.navHit(x, box.Top+1) {
		t.Fatal("a press below the title row must not hit the navigation")
	}
	b.handleMouseKey(fmt.Sprintf("mouse-left@%d,%d", x, box.Top))
	if b.currentID != 0 {
		t.Fatalf("expected the navigation press to return to the list, got record %d", b.currentID)
	}
}

// TestRecordBrowserTreeScroll verifies the browser's focus rule: the
// record list's selection is the one focus, so the up, down, page, and
// home/end keys move it in the list view and scroll the tree view's
// content, while the tree's structure stays pointer-driven. See
// TheoryOfRecordBrowser.
func TestRecordBrowserTreeScroll(t *testing.T) {
	var out strings.Builder
	var ops []tree.WriteOp
	for i := 0; i < 10; i++ {
		content := fmt.Sprintf("event %d", i)
		if i == 0 {
			// A multi-line body makes the node expandable, so the
			// pointer's double click has an observable target.
			content = "event 0\nline two\nline three"
		}
		ops = append(ops, tree.WriteOp{
			Parent:  "root",
			Name:    fmt.Sprintf("node-%d", i),
			Type:    tree.TypeUsage,
			Author:  tree.AuthorProgram,
			Content: content,
		})
	}
	tr, err := tree.New().WriteAll(ops...)
	if err != nil {
		t.Fatal(err)
	}
	b := newRecordBrowserForTest(
		func() ([]records.SessionInfo, error) {
			return []records.SessionInfo{
				{ID: 2, Command: "next", StartTime: "2026-01-02T03:04:05Z", Status: "success", OpCount: 10},
				{ID: 1, Command: "ai", StartTime: "2026-01-01T03:04:05Z", Status: "success", OpCount: 10},
			}, nil
		},
		func(int64) (*tree.Tree, error) { return tr, nil },
		0,
		&out,
	)
	// A short pane makes the tree's content overflow, so the scroll
	// keys have somewhere to move.
	b.height = 4
	b.loadList()

	// The list view moves its selection.
	b.handleKey("down")
	if b.selected != 1 {
		t.Fatalf("expected the down key to move the list selection, got %d", b.selected)
	}
	b.handleKey("up")
	if b.selected != 0 {
		t.Fatalf("expected the up key to move the list selection back, got %d", b.selected)
	}

	// The tree view scrolls its content; no key moves a focus.
	b.openRecord(2)
	b.handleKey("down")
	if off := b.treeScroll().Offset; off != 1 {
		t.Fatalf("expected the down key to scroll the tree by one row, got offset %d", off)
	}
	b.handleKey("up")
	if off := b.treeScroll().Offset; off != 0 {
		t.Fatalf("expected the up key to scroll the tree back, got offset %d", off)
	}
	b.handleKey("pagedown")
	if off := b.treeScroll().Offset; off != 2 {
		t.Fatalf("expected the page-down key to scroll a page, got offset %d", off)
	}
	b.handleKey("end")
	end := b.treeScroll().Offset
	if end == 0 {
		t.Fatal("expected the end key to scroll the tree to its last rows")
	}
	b.handleKey("down")
	if off := b.treeScroll().Offset; off != end {
		t.Fatalf("expected a down key at the end to stay clamped, got offset %d", off)
	}
	b.handleKey("enter")
	if len(b.treePane.treeTab.expanded) != 0 {
		t.Fatal("expected Enter to be inert in the tree view")
	}
	b.handleKey("home")
	if off := b.treeScroll().Offset; off != 0 {
		t.Fatalf("expected the home key to return to the top, got offset %d", off)
	}

	// The tree's structure stays pointer-driven: a double click on an
	// expandable node's row toggles it through the shared Tree tab path.
	row := -1
	for _, r := range b.treePane.treeTab.rows {
		if r.name == "node-0" {
			row = r.startRow
		}
	}
	if row < 0 {
		t.Fatal("expected the rendered rows to carry the first node")
	}
	b.syncTreePane()
	box := b.tabBox()
	y := box.Top + 1 + row - b.treeScroll().Offset
	b.treePress(box.Left, y)
	b.treePress(box.Left, y)
	if !b.treePane.treeTab.expanded["node-0"] {
		t.Fatal("expected a double click on the node's row to expand it")
	}
}

// TestRecordBrowserTreeSwipe verifies the tree view's swipe contract: a
// press inside the tree's content area anchors a drag-scroll, so a swipe
// the terminal reports as a button-held drag scrolls the record from the
// press origin, the drag clamps at the content start, and the release
// ends the swipe. See TheoryOfRecordBrowser.
func TestRecordBrowserTreeSwipe(t *testing.T) {
	var out strings.Builder
	var ops []tree.WriteOp
	for i := 0; i < 20; i++ {
		ops = append(ops, tree.WriteOp{
			Parent:  "root",
			Name:    fmt.Sprintf("node-%d", i),
			Type:    tree.TypeUsage,
			Author:  tree.AuthorProgram,
			Content: fmt.Sprintf("event %d", i),
		})
	}
	tr, err := tree.New().WriteAll(ops...)
	if err != nil {
		t.Fatal(err)
	}
	b := newRecordBrowserForTest(
		func() ([]records.SessionInfo, error) {
			return []records.SessionInfo{
				{ID: 1, Command: "next", StartTime: "2026-01-02T03:04:05Z", Status: "success", OpCount: 20},
			}, nil
		},
		func(int64) (*tree.Tree, error) { return tr, nil },
		0,
		&out,
	)
	// A short pane makes the tree's content overflow, so the swipe has
	// somewhere to move.
	b.height = 8
	b.loadList()
	b.openRecord(1)
	b.syncTreePane()
	box := b.tabBox()

	pressX := box.Left + 2
	pressY := box.Top + 4
	b.handleMouseKey(fmt.Sprintf("mouse-left@%d,%d", pressX, pressY))
	start := b.treeScroll().Offset

	// A swipe up moves the content with the pointer, anchored to the
	// press origin.
	b.handleMouseKey(fmt.Sprintf("mouse-leftdrag@%d,%d", pressX, pressY-3))
	if off := b.treeScroll().Offset; off != start+3 {
		t.Fatalf("expected the swipe to scroll to %d, got %d", start+3, off)
	}
	// Swiping back to the origin returns the view to where it started.
	b.handleMouseKey(fmt.Sprintf("mouse-leftdrag@%d,%d", pressX, pressY))
	if off := b.treeScroll().Offset; off != start {
		t.Fatalf("expected the swipe back to scroll to %d, got %d", start, off)
	}
	// The drag clamps at the content start.
	b.handleMouseKey(fmt.Sprintf("mouse-leftdrag@%d,%d", pressX, pressY+50))
	if off := b.treeScroll().Offset; off != 0 {
		t.Fatalf("expected the swipe to clamp at 0, got %d", off)
	}
	// The release ends the swipe: later motion does not scroll.
	b.handleMouseKey(fmt.Sprintf("mouse-release@%d,%d", pressX, pressY))
	b.handleMouseKey(fmt.Sprintf("mouse-leftdrag@%d,%d", pressX, pressY-3))
	if off := b.treeScroll().Offset; off != 0 {
		t.Fatalf("expected the released swipe to leave the offset, got %d", off)
	}
}

// TestRecordBrowserTreeHorizontalScroll verifies that the left and right
// keys scroll the opened record's tree horizontally through the same
// Tree tab window the live session renders, the offset clamps to the
// content, and the list view ignores the keys. See TheoryOfRecordBrowser
// and TheoryOfTreeTab.
func TestRecordBrowserTreeHorizontalScroll(t *testing.T) {
	var out strings.Builder
	content := "HEAD-" + strings.Repeat("x", 200) + "-TAIL"
	tr, err := tree.New().WriteAll(tree.WriteOp{
		Parent: "root", Name: "node-1", Type: tree.TypeUsage,
		Author: tree.AuthorProgram, Content: content,
	})
	if err != nil {
		t.Fatal(err)
	}
	b := newRecordBrowserForTest(
		func() ([]records.SessionInfo, error) {
			return []records.SessionInfo{
				{ID: 1, Command: "next", StartTime: "2026-01-02T03:04:05Z", Status: "success", OpCount: 1},
			}, nil
		},
		func(int64) (*tree.Tree, error) { return tr, nil },
		0,
		&out,
	)
	b.loadList()
	// The list view ignores the left and right keys.
	b.handleKey("right")
	if off := b.treePane.treeTab.hOffset; off != 0 {
		t.Fatalf("the list view must ignore the right key, got offset %d", off)
	}
	b.openRecord(1)
	b.render()
	p := b.treePane
	p.mu.Lock()
	hMax := p.treeTab.hMax
	p.mu.Unlock()
	if hMax == 0 {
		t.Fatal("expected a horizontal scroll extent")
	}
	// The right key scrolls one step, and the left key returns.
	b.handleKey("right")
	if off := p.treeTab.hOffset; off != treeHScrollStep {
		t.Fatalf("expected the right key to scroll one step, got offset %d", off)
	}
	b.handleKey("left")
	if off := p.treeTab.hOffset; off != 0 {
		t.Fatalf("expected the left key to scroll back, got offset %d", off)
	}
	// Repeated right presses clamp at the content extent.
	for i := 0; i < 200; i++ {
		b.handleKey("right")
	}
	if off := p.treeTab.hOffset; off != hMax {
		t.Fatalf("expected the offset clamped to %d, got %d", hMax, off)
	}
}

// TestRecordBrowserOpenFailureOpensWithReason verifies that a record whose
// tree cannot be loaded still opens: the pane states that the record has
// no nodes and the reason renders at the screen's bottom row, so a listed
// record always answers a press where the user looked. See
// TheoryOfRecordOpenFailure.
func TestRecordBrowserOpenFailureOpensWithReason(t *testing.T) {
	var out strings.Builder
	b, _ := recordBrowserFixture(t, &out)
	b.loadList()
	// Record 1 has no recorded operations.
	b.selectRecord(2)
	b.handleKey("enter")
	if b.currentID != 1 {
		t.Fatalf("expected record 1 opened, got %d", b.currentID)
	}
	if b.err == "" {
		t.Fatal("expected the load failure to be reported")
	}
	b.render()
	rendered := out.String()
	for _, want := range []string{"no recorded operations", "no nodes in the recorded tree", "id 1"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in the opened record, got %q", want, rendered)
		}
	}
	// Esc returns to the list, so a broken record does not trap the browser.
	b.handleKey("esc")
	if b.currentID != 0 {
		t.Fatalf("expected the list view after esc, got record %d", b.currentID)
	}
}

// TestRecordBrowserPartialTreeRendersWithReason verifies that a record whose
// stream holds operations the tree cannot fully apply still renders: the
// reconstruction carries every operation that applied, and the skipped ones
// render as the reason at the screen's bottom row. Refusing the record would
// hide the session the user asked to read. See TheoryOfRecordOpenFailure and
// tree.TheoryOfReplayTolerance.
func TestRecordBrowserPartialTreeRendersWithReason(t *testing.T) {
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "api_error-1", Type: tree.TypeAPIError, Author: tree.AuthorProgram, Content: "rate limited"},
	)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	b := newRecordBrowserForTest(
		func() ([]records.SessionInfo, error) {
			return []records.SessionInfo{{
				ID: 9, Command: "go_module", StartTime: "2026-01-09T03:04:05Z", Status: "error", OpCount: 2,
			}}, nil
		},
		func(int64) (*tree.Tree, error) {
			return tr, tree.ReplayProblems{{
				Index: 1,
				Op:    tree.Op{Kind: tree.OpWrite, Name: "api_error-2"},
				Err:   tree.ErrDuplicateName,
			}}
		},
		0,
		&out,
	)
	b.loadList()
	b.handleKey("enter")
	if b.currentID != 9 {
		t.Fatalf("expected record 9 opened, got %d", b.currentID)
	}
	b.render()
	rendered := out.String()
	for _, want := range []string{"rate limited", "replay skipped 1 operation"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("expected %q in the opened record, got %q", want, rendered)
		}
	}
	if strings.Contains(rendered, "no nodes in the recorded tree") {
		t.Fatalf("the partial tree must render, got %q", rendered)
	}
}

// TestRecordBrowserEnabledFollowsAnalyze verifies the browser marker: the
// record command's browsing modes select the dedicated browser, and the
// analysis mode withdraws the marker so the analysis keeps the generation
// TUI. The marker is a provider of the command's own Analyze flag, so the
// decision follows the parsed flags. See TheoryOfRecordBrowser.
func TestRecordBrowserEnabledFollowsAnalyze(t *testing.T) {
	scope := RecordCommand.Scope(dscope.New(dscope.Methods(new(Module))...))
	if !bool(scope.Get[RecordBrowserEnabled]()) {
		t.Fatal("a browsing record command must select the browser")
	}
	analyzing := scope.Fork(func() records.Analyze { return true })
	if bool(analyzing.Get[RecordBrowserEnabled]()) {
		t.Fatal("the analysis mode must keep the generation TUI")
	}
}
