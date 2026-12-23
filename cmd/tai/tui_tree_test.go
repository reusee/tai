package main

import (
	"strings"
	"testing"
	"time"

	"github.com/clipperhouse/displaywidth"
	"github.com/reusee/tai/taiui"
	"github.com/reusee/tai/tree"
)

// treeWithFinishNode builds a tree whose only message node is a finish
// node, the minimal tree a setTree call consumes to clear the
// generating hint. See TheoryOfTreeTab.
func treeWithFinishNode(t *testing.T) *tree.Tree {
	t.Helper()
	tr, err := tree.New().Write("root", "finish-1", tree.TypeFinish, tree.AuthorProgram, "finish: stop")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// treeWithMultilineNode builds a tree with one multi-line event node,
// the fixture the Tree tab's collapse tests use. See TheoryOfTreeTab.
func treeWithMultilineNode(t *testing.T) *tree.Tree {
	t.Helper()
	tr, err := tree.New().Write("root", "handoff-1", tree.TypeHandoff, tree.AuthorProgram,
		"handoff summary:\nline one\nline two\nline three")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// TestSetTreeConsumesSignals verifies that setTree consumes the tree's
// new nodes once: an attempt node opens the output section the attempt
// will fill, a finish node clears the generating hint, and
// re-delivering the same tree triggers nothing again. setTree takes
// t.mu itself, so the test calls it outside the lock and inspects the
// state under the lock. See TheoryOfTreeTab and
// TheoryOfTUIOutputSections.
func TestSetTreeConsumesSignals(t *testing.T) {
	tui := newTUIForTest()
	tui.generating = true
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "attempt-1", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 1 (1/3)"},
		tree.WriteOp{Parent: "root", Name: "finish-1", Type: tree.TypeFinish, Author: tree.AuthorProgram, Content: "finish: stop"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.setTree(tr)

	tui.mu.Lock()
	if tui.pendingOwner == nil || tui.pendingOwner.attempt != 1 {
		t.Fatalf("expected pending owner attempt 1, got %+v", tui.pendingOwner)
	}
	if tui.generating {
		t.Fatal("expected the finish node to clear the generating hint")
	}
	if !tui.tabs.Expanded[0] {
		t.Fatal("the tree tab should auto-expand on consumed nodes")
	}
	// Re-arm the signals, release the lock, and re-deliver the same tree:
	// the already-seen nodes must not re-trigger anything.
	tui.pendingOwner = nil
	tui.generating = true
	tui.mu.Unlock()
	tui.setTree(tr)

	tui.mu.Lock()
	defer tui.mu.Unlock()
	if tui.pendingOwner != nil || !tui.generating {
		t.Fatal("re-delivered nodes must not re-trigger the signals")
	}
}

// TestTreeNodeCollapsedByDefault verifies the display contract: a node
// with multi-line content renders one collapsed header line by default
// showing the category, type, and content preview while the node name
// and author stay hidden; expanding reveals the name and author on the
// header and moves the content — first line included — onto the rows
// below the header, where a content row never folds it. The display
// width is wide enough for the header and the elapsed timer to stay on
// one line. See TheoryOfTreeTab.
func TestTreeNodeCollapsedByDefault(t *testing.T) {
	tui := newTUIForTest()
	tui.treeView = treeWithMultilineNode(t)
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 1 {
		t.Fatalf("expected 1 collapsed row, got %d: %v", len(display), displayTexts(display))
	}
	if !strings.Contains(display[0].Text, "event") ||
		!strings.Contains(display[0].Text, "handoff") ||
		!strings.Contains(display[0].Text, "3 more lines") {
		t.Fatalf("unexpected collapsed header: %q", display[0].Text)
	}
	// The collapsed row hides the node name and author.
	if strings.Contains(display[0].Text, "handoff-1") ||
		strings.Contains(display[0].Text, "program") {
		t.Fatalf("the collapsed header must hide the name and author, got %q", display[0].Text)
	}
	// Expanding reveals the name and author on the header and the
	// content rows: the header carries no content, and every content
	// line starts on the row below it.
	tui.toggleTreeNodeAtRow(0)
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 5 {
		t.Fatalf("expected 5 expanded rows (header + 4 content lines), got %d", len(display))
	}
	if !strings.Contains(display[0].Text, "handoff-1") ||
		!strings.Contains(display[0].Text, "program") {
		t.Fatalf("the expanded header must reveal the name and author, got %q", display[0].Text)
	}
	if strings.Contains(display[0].Text, "handoff summary") {
		t.Fatalf("the expanded header must not carry content, got %q", display[0].Text)
	}
	for _, want := range []string{"line one", "line two", "line three"} {
		found := false
		for _, line := range display {
			if strings.Contains(line.Text, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %q in the expanded display, got %v", want, display)
		}
	}
	// A content row of an expanded node never folds it.
	tui.toggleTreeNodeAtRow(2)
	display2 := tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display2) != 5 {
		t.Fatalf("a body press must not fold the expanded node, got %d rows", len(display2))
	}
}

// TestTreeSummaryNodesExpandedByDefault verifies the reading default: a
// block::summary node renders its full content without a click, while
// every other type starts collapsed; the fold control still folds it,
// and a single-line summary — which hides nothing — keeps the one-row
// index form. See TheoryOfTreeTab.
func TestTreeSummaryNodesExpandedByDefault(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "summary-1", Type: tree.TypeSummary, Author: tree.AuthorModel, Content: "head\nline one\nline two"},
		tree.WriteOp{Parent: "root", Name: "summary-2", Type: tree.TypeSummary, Author: tree.AuthorModel, Content: "one line only"},
		tree.WriteOp{Parent: "root", Name: "handoff-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.setTree(tr)
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	// The multi-line summary expands to its header plus three content
	// rows, the single-line summary stays one row, and the handoff node
	// starts collapsed.
	if len(display) != 6 {
		t.Fatalf("expected 6 rows, got %d: %v", len(display), displayTexts(display))
	}
	found := false
	for _, line := range display {
		if strings.Contains(line.Text, "line two") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the summary node must render its content expanded, got %v", displayTexts(display))
	}
	// The fold control still folds it back to the one-row index form.
	summaryRow := -1
	for _, r := range tui.treeTab.rows {
		if r.name == "summary-1" {
			summaryRow = r.startRow
		}
	}
	if summaryRow < 0 {
		t.Fatal("expected summary-1 in the display rows")
	}
	tui.toggleTreeNodeAtRow(summaryRow)
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 3 {
		t.Fatalf("expected the folded summary at one row, got %d rows: %v", len(display), displayTexts(display))
	}
}

// TestTreeProjectionCycle verifies the projection cycling: the modes
// walk all, summary, model, stream; the summary and model projections
// keep the shown nodes' ancestors so the outline stays readable; and
// the left status states the current projection. The collapsed rows
// hide node names, so the assertions read the content previews. The
// pane is wide enough that the tree form is not replaced by the
// width-driven stream default. See TheoryOfTreeTab and
// TheoryOfTabTitleStatus.
func TestTreeProjectionCycle(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task"},
		tree.WriteOp{Parent: "root", Name: "model-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "resp"},
		tree.WriteOp{Parent: "model-1", Name: "summary-1", Type: tree.TypeSummary, Author: tree.AuthorModel, Content: "condensed"},
		tree.WriteOp{Parent: "root", Name: "model-2", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "extra"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr

	display := tui.treeDisplay(120, panelStyle.BaseBG)
	contains := func(sub string) bool {
		for _, line := range display {
			if strings.Contains(line.Text, sub) {
				return true
			}
		}
		return false
	}

	// All mode: every node.
	if len(display) < 4 {
		t.Fatalf("expected the full outline, got %d rows", len(display))
	}
	for _, want := range []string{"task", "resp", "condensed", "extra"} {
		if !contains(want) {
			t.Fatalf("expected %q in the all projection, got %v", want, displayTexts(display))
		}
	}

	// Summary projection: the summary node plus its ancestors; the
	// sibling model node and the user node are pruned.
	tui.cycleTreeView()
	if tui.treeTab.mode != treeViewSummary {
		t.Fatalf("expected the summary projection, got %d", tui.treeTab.mode)
	}
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	for _, want := range []string{"resp", "condensed"} {
		if !contains(want) {
			t.Fatalf("expected %q in the summary projection, got %v", want, displayTexts(display))
		}
	}
	for _, dontWant := range []string{"task", "extra"} {
		if contains(dontWant) {
			t.Fatalf("the %q node must be pruned from the summary projection, got %v", dontWant, displayTexts(display))
		}
	}
	if got := tui.treeStatus(); got != "view summary" {
		t.Fatalf("unexpected projection status: %q", got)
	}

	// Model projection: every model-authored node plus its ancestors.
	tui.cycleTreeView()
	if tui.treeTab.mode != treeViewModel {
		t.Fatalf("expected the model projection, got %d", tui.treeTab.mode)
	}
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	for _, want := range []string{"resp", "condensed", "extra"} {
		if !contains(want) {
			t.Fatalf("expected %q in the model projection, got %v", want, displayTexts(display))
		}
	}
	if contains("task") {
		t.Fatalf("the user node must be pruned from the model projection, got %v", displayTexts(display))
	}
	if got := tui.treeStatus(); got != "view model" {
		t.Fatalf("unexpected projection status: %q", got)
	}

	// The stream projection flattens the whole tree.
	tui.cycleTreeView()
	if tui.treeTab.mode != treeViewStream {
		t.Fatalf("expected the stream projection, got %d", tui.treeTab.mode)
	}
	if got := tui.treeStatus(); !strings.HasPrefix(got, "view stream") {
		t.Fatalf("unexpected projection status: %q", got)
	}

	// The projection wraps around to all.
	tui.cycleTreeView()
	if tui.treeTab.mode != treeViewAll {
		t.Fatalf("expected the projection to wrap to all, got %d", tui.treeTab.mode)
	}
}

// TestTreeToggleLastExpandable verifies that Enter expands or collapses
// the last expandable node in depth-first order — typically the latest
// handoff or completion summary. The display width keeps the collapsed
// header on one line. See TheoryOfTreeTab.
func TestTreeToggleLastExpandable(t *testing.T) {
	tui := newTUIForTest()
	tui.treeView = treeWithMultilineNode(t)
	tui.toggleLastTreeExpandable()
	tui.mu.Lock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 5 {
		t.Fatalf("expected the last expandable node expanded, got %d rows", len(display))
	}
	tui.toggleLastTreeExpandable()
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 1 {
		t.Fatalf("expected the node collapsed again, got %d rows", len(display))
	}
}

// TestTreeCollapseAllToggle verifies the c key's fold of the tree
// nodes: the first press snapshots the expanded nodes and folds every
// node to its one-line header while the view stays anchored on the
// items the user was reading; the next press restores the expansions;
// a manual expand breaks the all-collapsed state, so the next press
// folds and re-snapshots again; and a node that arrives after the
// snapshot keeps the collapsed form on restore. See TheoryOfTreeTab.
func TestTreeCollapseAllToggle(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
		tree.WriteOp{Parent: "root", Name: "plain-1", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "one line"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr

	// Expand wide-1, then fold: every node shows one header row, and
	// the view stays anchored instead of jumping to the top.
	tui.mu.Lock()
	tui.toggleTreeNodeByName("wide-1")
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.mu.Unlock()
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 2 {
		t.Fatalf("expected every node folded to one row, got %d rows", len(display))
	}

	// Press again: wide-1 expands again with its content — first line
	// included — below the header.
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 4 {
		t.Fatalf("expected wide-1 expanded again, got %d rows", len(display))
	}

	// A manual expand after the fold breaks the all-collapsed state:
	// the next press folds and re-snapshots instead of restoring.
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	tui.toggleTreeNodeByName("wide-1")
	tui.mu.Unlock()
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 2 {
		t.Fatalf("expected the manual expand to be folded, got %d rows", len(display))
	}

	// The next press restores the manual expand.
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 4 {
		t.Fatalf("expected the manual expand restored, got %d rows", len(display))
	}

	// A node that arrives after the snapshot keeps the collapsed form
	// on restore: the snapshot carries only the nodes it captured.
	tr2, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
		tree.WriteOp{Parent: "root", Name: "late-1", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "late\nbody"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr2
	tui.collapseAllTreeNodes()
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 4 {
		t.Fatalf("expected wide-1 expanded and late-1 collapsed, got %d rows", len(display))
	}
}

// TestTreeCollapseAllKeepsAnchor verifies that the c key's fold keeps
// the view anchored: the node that held the pane's top row before the
// fold stays the first visible row after it, so the items the user
// was reading remain in view instead of the list jumping to the top.
// The tab order is Tree (0) / Output (1) / Logs (2). See
// TheoryOfTreeTab.
func TestTreeCollapseAllKeepsAnchor(t *testing.T) {
	tui := newTUIForTest()
	// Twelve multi-line nodes: 36 display rows when all expanded (one
	// header plus two body lines each), so the folded 12-row list
	// still exceeds the pane and anchoring is observable.
	var ops []tree.WriteOp
	for i := 0; i < 12; i++ {
		ops = append(ops, tree.WriteOp{
			Parent: "root", Name: string(rune('a' + i)),
			Type: tree.TypeHandoff, Author: tree.AuthorProgram,
			Content: "head\nbody",
		})
	}
	tr, err := tree.New().WriteAll(ops...)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	tui.width, tui.height = 80, 8
	// The Tree tab (index 0) is expanded and focused by default; every
	// node is expanded so the display has 36 rows and the pane scrolls.
	tui.tabs.Expanded[0] = true
	tui.tabs.Focus = 0
	for i := 0; i < 12; i++ {
		tui.toggleTreeNodeByName(string(rune('a' + i)))
	}
	// Record the expanded display's rows and start the view on node f:
	// the fold's anchor lookup reads the rows the view renders with, so
	// the offset and the recorded rows must agree.
	box := tui.tabs.Boxes(80, 8)[0]
	tui.treeDisplay(treeContentWidth(box.Width()), panelStyle.BaseBG)
	anchor := -1
	for _, r := range tui.treeTab.rows {
		if r.name == "f" {
			anchor = r.startRow
		}
	}
	if anchor < 0 {
		t.Fatal("expected node f in the expanded display")
	}
	tui.scrolls[0].Offset = anchor
	tui.scrolls[0].Follow = false
	tui.mu.Unlock()

	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	offset := tui.scrolls[0].Offset
	anchorStart := -1
	for _, r := range tui.treeTab.rows {
		if r.name == "f" {
			anchorStart = r.startRow
		}
	}
	tui.mu.Unlock()
	if len(display) != 12 {
		t.Fatalf("expected every node folded to one row, got %d rows", len(display))
	}
	if anchorStart < 0 {
		t.Fatal("expected node f in the folded display")
	}
	if offset != anchorStart {
		t.Fatalf("expected the view anchored on node f's header row %d, got offset %d", anchorStart, offset)
	}

	// The next press restores the expansions.
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 36 {
		t.Fatalf("expected the expansions restored, got %d rows", len(display))
	}
}

// TestTreeCollapseAllTruncatedHeaderExpanded verifies that the c key's
// fold counts every expanded node — including one whose single-line
// header truncates at the pane width, expandable in the display but not
// per the multi-line predicate — so a manual expand of it breaks the
// all-collapsed state and the next press folds and re-snapshots instead
// of restoring a stale snapshot. See TheoryOfTreeTab.
func TestTreeCollapseAllTruncatedHeaderExpanded(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
		tree.WriteOp{Parent: "root", Name: "long-1", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: strings.Repeat("x", 200)},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[1] = true
	tui.toggleTreeNodeByName("wide-1")
	tui.toggleTreeNodeByName("long-1")
	tui.mu.Unlock()

	// First press folds everything.
	tui.collapseAllTreeNodes()

	// Manually expand the truncated-header node, then press again:
	// the manual expand breaks the all-collapsed state, so the press
	// folds and re-snapshots instead of restoring the stale snapshot.
	tui.mu.Lock()
	tui.toggleTreeNodeByName("long-1")
	tui.mu.Unlock()
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	expandedLong := tui.treeTab.expanded["long-1"]
	tui.mu.Unlock()
	if len(display) != 2 {
		t.Fatalf("expected every node folded to one row after the manual-expand press, got %d rows", len(display))
	}
	if expandedLong {
		t.Fatal("expected long-1 folded after the manual-expand press")
	}

	// The next press restores the manual expand.
	tui.collapseAllTreeNodes()
	tui.mu.Lock()
	expandedLong = tui.treeTab.expanded["long-1"]
	tui.mu.Unlock()
	if !expandedLong {
		t.Fatal("expected the manual expand restored")
	}
}

// TestTreeExpandScrollsToNodeStart verifies the expansion invariant:
// every expansion path — a press on the node's rows, and Enter on the
// last expandable node — scrolls the view to the node's first display
// row and stops following the tail; collapsing never scrolls. The
// fixture puts the multi-line node far enough down that its first row
// sits inside the scrollable range, so the expected offset is exact.
// See TheoryOfTreeTab.
func TestTreeExpandScrollsToNodeStart(t *testing.T) {
	tui := newTUIForTest()
	wideContent := "wide header\n" + strings.TrimRight(strings.Repeat("wide body\n", 30), "\n")
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "plain-1", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "one"},
		tree.WriteOp{Parent: "root", Name: "plain-2", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "two"},
		tree.WriteOp{Parent: "root", Name: "plain-3", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "three"},
		tree.WriteOp{Parent: "root", Name: "plain-4", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "four"},
		tree.WriteOp{Parent: "root", Name: "plain-5", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "five"},
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: wideContent},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	tui.scrolls[0].Follow = true
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	display := tui.treeDisplay(treeContentWidth(box.Width()), panelStyle.BaseBG)
	if len(display) != 6 {
		t.Fatalf("expected 6 collapsed rows, got %d", len(display))
	}
	tui.mu.Unlock()

	// A press on the wide node's row expands it and scrolls the view
	// to its first display row.
	tui.mu.Lock()
	tui.toggleTreeNodeAtRow(5)
	offset := tui.scrolls[0].Offset
	follow := tui.scrolls[0].Follow
	expanded := tui.treeTab.expanded["wide-1"]
	tui.mu.Unlock()
	if !expanded {
		t.Fatal("the row press must expand wide-1")
	}
	if offset != 5 || follow {
		t.Fatalf("expanding must scroll to the node's first row and stop following, got offset %d follow %v", offset, follow)
	}

	// Enter collapses the last expandable node without scrolling.
	tui.toggleLastTreeExpandable()
	tui.mu.Lock()
	collapsed := !tui.treeTab.expanded["wide-1"]
	collapseOffset := tui.scrolls[0].Offset
	tui.mu.Unlock()
	if !collapsed || collapseOffset != 5 {
		t.Fatalf("collapsing must not scroll, got collapsed=%v offset=%d", collapsed, collapseOffset)
	}

	// Enter expands it again, scrolling to its first row once more.
	tui.toggleLastTreeExpandable()
	tui.mu.Lock()
	reexpanded := tui.treeTab.expanded["wide-1"]
	reoffset := tui.scrolls[0].Offset
	tui.mu.Unlock()
	if !reexpanded || reoffset != 5 {
		t.Fatalf("re-expanding must scroll to the node's first row, got expanded=%v offset=%d", reexpanded, reoffset)
	}
}

// TestTreeProjectionAncestors verifies that a projection keeps the
// shown nodes' ancestors, so a summary node stays readable in its path
// context. The collapsed rows hide node names, so the assertions read
// the content previews. See TheoryOfTreeTab.
func TestTreeProjectionAncestors(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task"},
		tree.WriteOp{Parent: "user-1", Name: "model-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "resp"},
		tree.WriteOp{Parent: "model-1", Name: "summary-1", Type: tree.TypeSummary, Author: tree.AuthorModel, Content: "sum"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.cycleTreeView() // summary: summary-1 plus ancestors
	if tui.treeTab.mode != treeViewSummary {
		t.Fatalf("expected the summary projection, got %d", tui.treeTab.mode)
	}
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(60, panelStyle.BaseBG)
	for _, want := range []string{"task", "resp", "sum"} {
		found := false
		for _, line := range display {
			if strings.Contains(line.Text, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %q in the summary projection, got %v", want, display)
		}
	}
}

// TestTreeAttemptJumpMarker verifies that an attempt node's header
// carries the jump marker and parses the attempt number its content
// carries. See TheoryOfTreeTab and TheoryOfTUIOutputSections.
func TestTreeAttemptJumpMarker(t *testing.T) {
	tr, err := tree.New().Write("root", "attempt-1", tree.TypeAttempt, tree.AuthorProgram,
		"attempt 3 (1/3)")
	if err != nil {
		t.Fatal(err)
	}
	node, _ := tr.Node("attempt-1")
	if header := treeHeaderText(node, 0, false, "", displaywidth.Options{}, treeAlignments{}); !strings.HasSuffix(header, eventJumpMarker) {
		t.Fatalf("expected the jump marker on the attempt header, got %q", header)
	}
	num, ok := attemptNumberOf(node.Content)
	if !ok || num != 3 {
		t.Fatalf("attemptNumberOf(%q) = %d, %v; want 3, true", node.Content, num, ok)
	}
}

// TestTreeElapsedTimer verifies that a node's first display line
// right-aligns the elapsed timer and a wrapped header never collides
// with it. See TheoryOfTreeTab.
func TestTreeElapsedTimer(t *testing.T) {
	tui := newTUIForTest()
	tui.startTime = time.Now().Add(-70 * time.Second)
	tr, err := tree.New().Write("root", "attempt-1", tree.TypeAttempt, tree.AuthorProgram,
		"attempt 1 (1/3)")
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(80, panelStyle.BaseBG)
	if len(display) == 0 {
		t.Fatal("expected display rows")
	}
	if !strings.Contains(display[0].Text, "+1:10") {
		t.Fatalf("expected the elapsed timer on the header row, got %q", display[0].Text)
	}
}

// TestTreeTimerClickShowsCreatedTime verifies that a left press on a
// node's right-aligned timer switches that node's time column to its
// concrete creation time and a second press returns the elapsed form,
// while a press on the node's text keeps the elapsed form. See
// TheoryOfTreeTab.
func TestTreeTimerClickShowsCreatedTime(t *testing.T) {
	tui := newTUIForTest()
	start := time.Now().Add(-time.Minute).Truncate(time.Second)
	created := start.Add(10 * time.Second)
	tui.startTime = start
	tr, err := tree.New().WriteAll(tree.WriteOp{
		Parent: "root", Name: "attempt-1", Type: tree.TypeAttempt,
		Author: tree.AuthorProgram, Content: "attempt 1", InsertTime: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(display) == 0 {
		t.Fatal("expected display rows")
	}
	elapsed := formatTreeElapsed(10 * time.Second)
	if !strings.HasSuffix(display[0].Text, elapsed) {
		t.Fatalf("expected the elapsed timer, got %q", display[0].Text)
	}
	// The time column right-aligns on the header row, so its last cell
	// belongs to the timer.
	timerX, timerY := box.Left+contentWidth-1, box.Top+1
	tui.treeAtClick(timerX, timerY)
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if !strings.HasSuffix(display[0].Text, formatTreeTime(created)) {
		t.Fatalf("expected the creation time after the timer press, got %q", display[0].Text)
	}
	tui.treeAtClick(timerX, timerY)
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if !strings.HasSuffix(display[0].Text, elapsed) {
		t.Fatalf("expected the elapsed form after the second press, got %q", display[0].Text)
	}
	// A press on the node's text keeps the elapsed form: the timer is the
	// only single-press target of the time column.
	tui.treeAtClick(box.Left+3, timerY)
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if !strings.HasSuffix(display[0].Text, elapsed) {
		t.Fatalf("a press on the text must not switch the time column, got %q", display[0].Text)
	}
}

// TestTreeStreamTimerClickShowsCreatedTime verifies the timer toggle in
// the flat stream projection: the stream row right-aligns the same time
// column, and a press on its cells switches the row to the node's
// concrete creation time. See TheoryOfTreeTab.
func TestTreeStreamTimerClickShowsCreatedTime(t *testing.T) {
	tui := newTUIForTest()
	start := time.Now().Add(-time.Minute).Truncate(time.Second)
	created := start.Add(10 * time.Second)
	tui.startTime = start
	tr, err := tree.New().WriteAll(tree.WriteOp{
		Parent: "root", Name: "attempt-1", Type: tree.TypeAttempt,
		Author: tree.AuthorProgram, Content: "attempt 1", InsertTime: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	tui.treeTab.mode = treeViewStream
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(display) == 0 {
		t.Fatal("expected display rows")
	}
	elapsed := formatTreeElapsed(10 * time.Second)
	if !strings.HasSuffix(display[0].Text, elapsed) {
		t.Fatalf("expected the elapsed timer in the stream view, got %q", display[0].Text)
	}
	timerX, timerY := box.Left+contentWidth-1, box.Top+1
	tui.treeAtClick(timerX, timerY)
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if !strings.HasSuffix(display[0].Text, formatTreeTime(created)) {
		t.Fatalf("expected the creation time in the stream view, got %q", display[0].Text)
	}
}

func TestTreeLineColorRules(t *testing.T) {
	prev := treeColorRules
	defer func() { treeColorRules = prev }()

	node := &tree.Node{Type: tree.TypeError, Author: tree.AuthorProgram}
	treeColorRules = nil
	if got := treeLineColor(node); got != taiui.NoColor {
		t.Fatalf("no rules: color = %v, want NoColor", got)
	}

	// A rule's type field matches the full structured type or its name
	// segment, and the first matching rule wins.
	treeColorRules = []treeColorRule{
		{nodeType: "error", color: taiui.HexColor(0xff0000)},
		{author: "user", color: taiui.HexColor(0x00ff00)},
	}
	if got := treeLineColor(node); got != taiui.HexColor(0xff0000) {
		t.Fatalf("type match: color = %v, want red", got)
	}
	user := &tree.Node{Type: tree.TypeUser, Author: tree.AuthorUser}
	if got := treeLineColor(user); got != taiui.HexColor(0x00ff00) {
		t.Fatalf("author match: color = %v, want green", got)
	}

	treeColorRules = []treeColorRule{
		{nodeType: "message", color: taiui.HexColor(0x0000ff)},
		{author: "user", color: taiui.HexColor(0x00ff00)},
	}
	if got := treeLineColor(user); got != taiui.HexColor(0x00ff00) {
		t.Fatalf("type mismatch falls through: color = %v, want green", got)
	}
	model := &tree.Node{Type: tree.TypeModel, Author: tree.AuthorModel}
	if got := treeLineColor(model); got != taiui.NoColor {
		t.Fatalf("no match: color = %v, want NoColor", got)
	}

	// A full structured type matches exactly and never a sibling kind.
	treeColorRules = []treeColorRule{{nodeType: "event::usage", color: taiui.HexColor(0x00ffff)}}
	usage := &tree.Node{Type: tree.TypeUsage}
	if got := treeLineColor(usage); got != taiui.HexColor(0x00ffff) {
		t.Fatalf("full type match: color = %v, want cyan", got)
	}
	if got := treeLineColor(model); got != taiui.NoColor {
		t.Fatalf("a full-type rule must not match another type: color = %v", got)
	}
}

// TestTreeHeaderAlignment verifies the global column alignment: the
// type text carries the type's first and second parts separated by
// aligned whitespace in place of the "::" separator, so the second
// parts start at the same display column on every row of the same
// indent — a deeper row shifts them right by one indent — while the
// content column stays at one fixed display column on every row. Emoji
// fragments differ in byte length, so the columns are measured in
// display width, the same measurement the renderer pads with. See
// TheoryOfTreeTab.
func TestTreeHeaderAlignment(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "a", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "x"},
		tree.WriteOp{Parent: "root", Name: "longer-name", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "y"},
		tree.WriteOp{Parent: "longer-name", Name: "deep", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "z"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 3 {
		t.Fatalf("expected 3 rows, got %d: %v", len(display), displayTexts(display))
	}
	options := taiui.DisplayWidthOptions()
	// columnOf returns the display column of the fragment's first byte:
	// the renderer pads in display columns, so the alignment contract
	// is a display-width contract, not a byte-offset one.
	columnOf := func(line taiui.Line, fragment string) (int, bool) {
		idx := strings.Index(line.Text, fragment)
		if idx < 0 {
			return 0, false
		}
		return options.String(line.Text[:idx]), true
	}
	// The type text carries no "::": the second part follows the first
	// after aligned whitespace.
	if strings.Contains(display[0].Text, "::") {
		t.Fatalf("the type text must not carry the :: separator, got %q", display[0].Text)
	}
	// The second parts line up on the two depth-0 rows.
	nameCol0, ok0 := columnOf(display[0], "user")
	nameCol1, ok1 := columnOf(display[1], "loop")
	if !ok0 || !ok1 || nameCol0 != nameCol1 {
		t.Fatalf("expected aligned type name columns, got %q and %q", display[0].Text, display[1].Text)
	}
	// The deeper node indents its whole type text: its second part sits
	// one indent right and lines up with the other second parts at that
	// indent.
	nameCol2, ok2 := columnOf(display[2], "user")
	if !ok2 || nameCol2 != nameCol0+treeIndentWidth {
		t.Fatalf("expected the deep node's type name one indent right, got %q", display[2].Text)
	}
	// The content column stays at one fixed display column on every row.
	contentCol0, ok0 := columnOf(display[0], "x")
	contentCol1, ok1 := columnOf(display[1], "y")
	if !ok0 || !ok1 || contentCol0 != contentCol1 {
		t.Fatalf("expected aligned content columns, got %q and %q", display[0].Text, display[1].Text)
	}
	contentCol2, ok2 := columnOf(display[2], "z")
	if !ok2 || contentCol2 != contentCol0 {
		t.Fatalf("expected the deep node's content at the fixed content column, got %q", display[2].Text)
	}
}

func TestUIStyleTreeColors(t *testing.T) {
	style := UIStyle{TreeColors: []TreeColorRule{{Type: "event", Color: "red"}}}
	merged := UIStyle{}.fillFrom(style)
	if len(merged.TreeColors) != 1 || merged.TreeColors[0].Type != "event" {
		t.Fatalf("fillFrom lost tree colors: %+v", merged.TreeColors)
	}
	rules := style.treeColorRulesOf()
	if len(rules) != 1 || rules[0].nodeType != "event" {
		t.Fatalf("treeColorRulesOf = %+v", rules)
	}
	if rules[0].color == taiui.NoColor || !rules[0].color.Valid() {
		t.Fatalf("decoded color = %v, want a valid color", rules[0].color)
	}
	empty := UIStyle{}.treeColorRulesOf()
	if len(empty) != 0 {
		t.Fatalf("empty style rules = %+v, want none", empty)
	}
}

// TestTreeTitleStatus verifies the title status: the viewport's first
// visible entry resolves to its loop and attempt — the loop alone
// when no attempt is visible, the pair under a goal run. See
// TheoryOfTreeTitleStatus.
func TestTreeTitleStatus(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "loop-1", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "loop one"},
		tree.WriteOp{Parent: "loop-1", Name: "attempt-1", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 1"},
		tree.WriteOp{Parent: "attempt-1", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task one"},
		tree.WriteOp{Parent: "root", Name: "loop-2", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "loop two"},
		tree.WriteOp{Parent: "loop-2", Name: "attempt-2", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 2"},
		tree.WriteOp{Parent: "attempt-2", Name: "user-2", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task two"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	// Record the row ranges at a fixed width: the status maps the
	// scroll offset onto the recorded rows.
	tui.treeDisplay(120, panelStyle.BaseBG)
	// The viewport top sits on loop-1: the loop alone, no attempt
	// visible.
	if status := tui.treeTitleStatus(); status != "loop 1" {
		t.Fatalf("expected the loop-only status at offset 0, got %q", status)
	}
	var attemptRow int
	for _, r := range tui.treeTab.rows {
		if r.name == "attempt-2" {
			attemptRow = r.startRow
		}
	}
	tui.scrolls[0].Offset = attemptRow
	if status := tui.treeTitleStatus(); status != "loop 2 / attempt 2" {
		t.Fatalf("expected the loop and attempt status, got %q", status)
	}
}

// TestTreeTitleStatusFreshRun verifies the fresh-run form: a system
// node with neither a loop nor an attempt ancestor shows no status,
// and an attempt under the root shows the attempt alone. See
// TheoryOfTreeTitleStatus.
func TestTreeTitleStatusFreshRun(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "system-1", Type: tree.TypeSystem, Author: tree.AuthorProgram, Content: "sys"},
		tree.WriteOp{Parent: "root", Name: "attempt-1", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 1"},
		tree.WriteOp{Parent: "attempt-1", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.treeDisplay(120, panelStyle.BaseBG)
	if status := tui.treeTitleStatus(); status != "" {
		t.Fatalf("expected no status on the system node, got %q", status)
	}
	var attemptRow int
	for _, r := range tui.treeTab.rows {
		if r.name == "attempt-1" {
			attemptRow = r.startRow
		}
	}
	tui.scrolls[0].Offset = attemptRow
	if status := tui.treeTitleStatus(); status != "attempt 1" {
		t.Fatalf("expected the attempt-only status, got %q", status)
	}
}

// TestTreeTitleStatusRunNesting verifies the run segment of the Tree tab's
// left status: a goal session nests its loops under run nodes, so a node's
// ancestors resolve to its run, loop, and attempt, and the run segment
// appears only when a run ancestor exists. See TheoryOfTabTitleStatus and
// pipeline.TheoryOfGoalRuns.
func TestTreeTitleStatusRunNesting(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "run-1", Type: tree.TypeRun, Author: tree.AuthorProgram, Content: "goal run 1"},
		tree.WriteOp{Parent: "run-1", Name: "loop-1", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "goal loop 1"},
		tree.WriteOp{Parent: "loop-1", Name: "attempt-1", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 1"},
		tree.WriteOp{Parent: "attempt-1", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.treeDisplay(120, panelStyle.BaseBG)
	var attemptRow int
	for _, r := range tui.treeTab.rows {
		if r.name == "attempt-1" {
			attemptRow = r.startRow
		}
	}
	tui.scrolls[0].Offset = attemptRow
	if got := tui.treeTitleStatus(); got != "run 1 / loop 1 / attempt 1" {
		t.Fatalf("unexpected status: %q", got)
	}
	tui.scrolls[0].Offset = 0
	if got := tui.treeTitleStatus(); got != "run 1" {
		t.Fatalf("expected the run segment alone at the run row, got %q", got)
	}
}

// titleFrameScreen captures the presented frame of one render, so a
// test reads the exact cells the overlay drew.
type titleFrameScreen struct {
	frame taiui.Frame
}

func (s *titleFrameScreen) Width() int  { return 20 }
func (s *titleFrameScreen) Height() int { return 1 }

func (s *titleFrameScreen) Present(f taiui.Frame) { s.frame = f }

// TestTitleStatusElement pins the left status element: it starts two
// cells after the box's left edge, the two leading cells stay untouched,
// the status carries the ordinary label color of the tab's focus state,
// and the status is clipped where the centered fixed name begins, so the
// name always survives. See TheoryOfTabTitleStatus.
func TestTitleStatusElement(t *testing.T) {
	screen := &titleFrameScreen{}
	row := taiui.Text(strings.Repeat(" ", 20), taiui.Box{Top: 0, Left: 0, Bottom: 1, Right: 20})
	el := titleStatusElement(taiui.Box{Top: 0, Left: 0, Bottom: 1, Right: 20}, "Tree", "view all / loop 1", false)
	taiui.Render(taiui.Overlay(row, el), screen)
	frame := screen.frame
	if got := frame.Cells[2].Rune; got != 'v' {
		t.Fatalf("expected the status to start at column 2, got %q", string(got))
	}
	for x := 0; x < 2; x++ {
		if c := frame.Cells[x]; c.Rune != ' ' {
			t.Fatalf("expected the two leading cells untouched, got %q at column %d", string(c.Rune), x)
		}
	}
	wantR, wantG, wantB := panelStyle.LabelFG.RGB()
	if r, g, b := frame.Cells[2].Style.Fg().RGB(); r != wantR || g != wantG || b != wantB {
		t.Fatalf("expected the ordinary label color %#x %#x %#x, got %#x %#x %#x",
			wantR, wantG, wantB, r, g, b)
	}
	// The 20-wide box centers the fixed name "Tree" at column 8: the
	// status stops before it, so the name's cells stay unpainted.
	if got := frame.Cells[8].Rune; got != ' ' {
		t.Fatalf("expected the status to stop before the centered name, got %q at column 8", string(got))
	}

	// A row too narrow to hold both shows the fixed name alone: the left
	// status element is dropped, because the tab's identity is what the
	// reader navigates by.
	if el := titleStatusElement(taiui.Box{Top: 0, Left: 0, Bottom: 1, Right: 6}, "Tree", "view all", false); el != nil {
		t.Fatalf("a row without room must drop the status, got %#v", el)
	}
}

// TestTreeExpansionWrapsBody verifies the expansion contract: a node
// collapsed renders one truncated header row, and expanding moves the
// content — first line included — onto the body rows below the header,
// wrapped at the pane width instead of truncated, so the full content
// becomes visible and no body row carries the truncation mark. The
// width keeps the pane on the tree form: the subtree control column
// widened the row's structure, so a narrower pane would fall back to
// the stream projection. See TheoryOfTreeTab and
// TheoryOfTreeSubtreeFold.
func TestTreeExpansionWrapsBody(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().Write("root", "wide-1", tree.TypeHandoff, tree.AuthorProgram,
		"first\n"+strings.Repeat("x", 200)+"\n"+strings.Repeat("y", 200))
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	// Collapsed: exactly one truncated header row.
	display := tui.treeDisplay(46, panelStyle.BaseBG)
	if len(display) != 1 {
		t.Fatalf("expected 1 collapsed row, got %d", len(display))
	}
	if !strings.Contains(display[0].Text, "…") {
		t.Fatalf("expected a truncated header, got %q", display[0].Text)
	}
	// Expanded: body lines wrap, never truncate; every row fits the
	// content width.
	tui.toggleTreeNodeAtRow(0)
	display = tui.treeDisplay(46, panelStyle.BaseBG)
	body := ""
	for i, line := range display {
		if w := displaywidth.String(line.Text); w > 46 {
			t.Fatalf("a display row must not exceed the content width, got %d: %q", w, line.Text)
		}
		if i == 0 {
			continue
		}
		if strings.Contains(line.Text, "…") {
			t.Fatalf("a body row must wrap, not truncate: %q", line.Text)
		}
		body += line.Text
	}
	// The expanded header carries no content; the body starts from the
	// first line and carries both 200-character runs in full.
	if strings.Contains(display[0].Text, "first") {
		t.Fatalf("the expanded header must not carry content, got %q", display[0].Text)
	}
	if !strings.Contains(body, "first") {
		t.Fatalf("the body must start from the first line, got %q", body)
	}
	if strings.Count(body, "x") != 200 || strings.Count(body, "y") != 200 {
		t.Fatalf("expansion must reveal the full content, got %q", body)
	}
}

// TestTreeExpandedContentStartsOnNextLine verifies the expanded form's
// layout contract: the header row carries the structural columns plus
// the name and author, and the content, first line included, starts on
// the row below the header. See TheoryOfTreeTab.
func TestTreeExpandedContentStartsOnNextLine(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().Write("root", "node-1", tree.TypeHandoff, tree.AuthorProgram,
		"first line\nsecond line")
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 1 {
		t.Fatalf("expected 1 collapsed row, got %d", len(display))
	}
	tui.toggleTreeNodeAtRow(0)
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 3 {
		t.Fatalf("expected 3 rows (header + 2 content lines), got %d: %v", len(display), displayTexts(display))
	}
	// The expanded header reveals the name and author and carries no
	// content. See TheoryOfTreeTab.
	if !strings.Contains(display[0].Text, "node-1") || !strings.Contains(display[0].Text, "program") {
		t.Fatalf("the expanded header must reveal the name and author, got %q", display[0].Text)
	}
	if strings.Contains(display[0].Text, "first line") || strings.Contains(display[0].Text, "second line") {
		t.Fatalf("the expanded header must not carry content, got %q", display[0].Text)
	}
	if !strings.Contains(display[1].Text, "first line") {
		t.Fatalf("the content must start on the row below the header, got %q", display[1].Text)
	}
	if !strings.Contains(display[2].Text, "second line") {
		t.Fatalf("expected the second content line on its own row, got %q", display[2].Text)
	}
}

// TestTreeExpandedContentSkipsLeadingBlankLines verifies that content
// beginning with blank lines — prompt constants conventionally begin
// with a newline after the Go raw-string backtick — previews from and
// expands to the first non-blank line: the collapsed header carries
// that line, and the expanded body renders the full content. See
// TheoryOfTreeTab.
func TestTreeExpandedContentSkipsLeadingBlankLines(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().Write("root", "node-1", tree.TypeSystem, tree.AuthorProgram,
		"\nfirst line\nsecond line")
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 1 {
		t.Fatalf("expected 1 collapsed row, got %d", len(display))
	}
	if !strings.Contains(display[0].Text, "first line") {
		t.Fatalf("the collapsed preview must carry the first non-blank line, got %q", display[0].Text)
	}
	tui.toggleTreeNodeAtRow(0)
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	if len(display) != 3 {
		t.Fatalf("expected 3 rows (header + 2 content lines), got %d: %v", len(display), displayTexts(display))
	}
	if !strings.Contains(display[1].Text, "first line") {
		t.Fatalf("the expanded body must start with the first non-blank line, got %q", display[1].Text)
	}
	if !strings.Contains(display[2].Text, "second line") {
		t.Fatalf("expected the second content line on its own row, got %q", display[2].Text)
	}
}

// TestTreeFoldColumnToggles verifies the fold column's contract: an
// expandable node carries the fold glyph in its fold slot on the
// header row, right of the type column; a press on the fold column's
// cells toggles the node and scrolls the view to its first row; a
// single-line node carries a blank slot; and the content column starts
// at one fixed display column on every row. See TheoryOfTreeTab.
func TestTreeFoldColumnToggles(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
		tree.WriteOp{Parent: "root", Name: "plain-1", Type: tree.TypeSynthesizedSummary, Author: tree.AuthorProgram, Content: "one line"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	display := tui.treeDisplay(treeContentWidth(box.Width()), panelStyle.BaseBG)
	rows := tui.treeTab.rows
	if len(rows) != 2 || !rows[0].expandable || rows[1].expandable {
		t.Fatalf("expected wide-1 expandable and plain-1 not, got %+v", rows)
	}
	align := tui.treeTab.align
	options := taiui.DisplayWidthOptions()
	columnOf := func(line taiui.Line, fragment string) (int, bool) {
		idx := strings.Index(line.Text, fragment)
		if idx < 0 {
			return 0, false
		}
		return options.String(line.Text[:idx]), true
	}
	// The fold glyph sits at the fold column on the expandable node's
	// header row; the single-line node's slot is blank. The content
	// column starts at one fixed display column on both rows.
	glyphCol, ok := columnOf(display[rows[0].startRow], sectionGlyphCollapsed)
	if !ok || glyphCol != align.foldX {
		t.Fatalf("expected the collapsed glyph at the fold column %d, got %d", align.foldX, glyphCol)
	}
	if strings.Contains(display[rows[1].startRow].Text, sectionGlyphCollapsed) {
		t.Fatalf("the single-line node must carry a blank slot, got %q", display[rows[1].startRow].Text)
	}
	contentCol0, ok0 := columnOf(display[rows[0].startRow], "head")
	contentCol1, ok1 := columnOf(display[rows[1].startRow], "one")
	if !ok0 || !ok1 || contentCol0 != contentCol1 {
		t.Fatalf("expected aligned content columns, got %q and %q", display[rows[0].startRow].Text, display[rows[1].startRow].Text)
	}
	foldPressX := box.Left + align.foldX
	foldPressY := box.Top + 1 + rows[0].startRow
	tui.mu.Unlock()

	// A press on the fold column's cells on the header row toggles the
	// node and scrolls the view to its first row.
	tui.mu.Lock()
	consumed := tui.toggleTreeControlAtClick(foldPressX, foldPressY)
	expanded := tui.treeTab.expanded["wide-1"]
	offset := tui.scrolls[0].Offset
	tui.mu.Unlock()
	if !consumed || !expanded {
		t.Fatalf("the fold press must toggle wide-1, got consumed=%v expanded=%v", consumed, expanded)
	}
	if offset != 0 {
		t.Fatalf("expanding a collapsed node must scroll to its first row, got offset %d", offset)
	}

	// A second press collapses the node again.
	tui.mu.Lock()
	consumed = tui.toggleTreeControlAtClick(foldPressX, foldPressY)
	collapsed := !tui.treeTab.expanded["wide-1"]
	tui.mu.Unlock()
	if !consumed || !collapsed {
		t.Fatalf("the second press must collapse wide-1, got consumed=%v collapsed=%v", consumed, collapsed)
	}
}

// TestTreeClickContracts verifies the Tree pane's press contract: a
// single press on a node's text is inert — it only records the pair —
// so reading never expands or folds a node by accident; a double-click
// toggles the node's expansion; a press at a different cell or after
// the window starts a new pair; and the fold column is the single-press
// toggle path. See TheoryOfTreeTab.
func TestTreeClickContracts(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().Write("root", "tree-1", tree.TypeHandoff, tree.AuthorProgram, "head\nbody")
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	tui.treeDisplay(treeContentWidth(box.Width()), panelStyle.BaseBG)
	// Column 5 sits in the text area, clear of the fold column; the
	// row below the title is the node's header row.
	textX, textY := box.Left+5, box.Top+1

	// A single press on the text is inert: the node stays collapsed.
	tui.treeAtClick(textX, textY)
	if tui.treeTab.expanded["tree-1"] {
		t.Fatal("a single press on the text must not expand the node")
	}
	// The second press at the same cell completes the double-click and
	// expands the node.
	tui.treeAtClick(textX, textY)
	if !tui.treeTab.expanded["tree-1"] {
		t.Fatal("the double-click must expand the node")
	}
	// The pair reset with the toggle, so the next single press is inert
	// and the one after folds the node.
	tui.treeAtClick(textX, textY)
	if !tui.treeTab.expanded["tree-1"] {
		t.Fatal("a single press after a toggle must not fold the node")
	}
	tui.treeAtClick(textX, textY)
	if tui.treeTab.expanded["tree-1"] {
		t.Fatal("the double-click on the header must fold the node")
	}
	// A press at a different cell starts a new pair instead of
	// completing the previous one.
	tui.treeAtClick(textX, textY)
	tui.treeAtClick(textX+1, textY)
	if tui.treeTab.expanded["tree-1"] {
		t.Fatal("a press at a different cell must not expand the node")
	}
	tui.treeAtClick(textX+1, textY)
	if !tui.treeTab.expanded["tree-1"] {
		t.Fatal("the pair at the new cell must expand the node")
	}
	// A press after the window records a new pair instead of completing
	// the recorded one, so the expanded node stays expanded.
	tui.treeAtClick(textX-1, textY)
	tui.lastTreePress = time.Now().Add(-2 * treeDoubleClickWindow)
	tui.treeAtClick(textX-1, textY)
	if !tui.treeTab.expanded["tree-1"] {
		t.Fatal("a press after the window must not fold the node")
	}
}

// TestTreeControlRow verifies the clamped control-row computation the
// render and press paths share: the header row when it is on screen,
// the viewport top when the header scrolled above it, and no control
// for a node with no visible row. See TheoryOfTreeTab.
func TestTreeControlRow(t *testing.T) {
	r := treeRowRange{name: "n", startRow: 2, endRow: 6, expandable: true}
	if row, ok := treeControlRow(r, 0, 4); !ok || row != 2 {
		t.Fatalf("expected the header row 2, got %d ok=%v", row, ok)
	}
	if row, ok := treeControlRow(r, 3, 4); !ok || row != 3 {
		t.Fatalf("expected the float at the viewport top 3, got %d ok=%v", row, ok)
	}
	if _, ok := treeControlRow(r, 6, 4); ok {
		t.Fatal("a node with no visible row carries no control")
	}
	below := treeRowRange{name: "b", startRow: 10, endRow: 12, expandable: true}
	if _, ok := treeControlRow(below, 0, 4); ok {
		t.Fatal("a node below the viewport carries no control")
	}
}

// TestTreeSubtreeFold verifies the subtree control column: a node with
// children carries the expand glyph in the pane's leftmost cells, a press
// there hides the node's whole subtree — every descendant — and turns the
// glyph, a second press restores the descendants, a leaf carries blank
// cells, and the content fold stays independent of the structural fold.
// The display-line counts are asserted on the display, because the fold
// hides nodes while the content fold adds lines to the node that stays.
// See TheoryOfTreeSubtreeFold.
func TestTreeSubtreeFold(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "parent-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
		tree.WriteOp{Parent: "parent-1", Name: "child-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "child"},
		tree.WriteOp{Parent: "child-1", Name: "grand-1", Type: tree.TypeSummary, Author: tree.AuthorModel, Content: "grand"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	tui.scrolls[0].Follow = false
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(tui.treeTab.rows) != 3 {
		t.Fatalf("expected one row range per collapsed node, got %d", len(tui.treeTab.rows))
	}
	if !tui.treeTab.rows[0].subtree || !tui.treeTab.rows[1].subtree || tui.treeTab.rows[2].subtree {
		t.Fatalf("expected the nodes with children to carry the subtree control, got %+v", tui.treeTab.rows)
	}
	leafRow := tui.treeTab.rows[2].startRow
	tui.floatTreeControls(box, display)
	if !strings.HasPrefix(display[0].Text, sectionGlyphExpanded+" ") {
		t.Fatalf("expected the expanded subtree glyph first, got %q", display[0].Text)
	}
	if !strings.HasPrefix(display[leafRow].Text, "  ") {
		t.Fatalf("a leaf must carry blank cells in the control column, got %q", display[leafRow].Text)
	}
	// Hovering the control column on a control row shows the reversed
	// glyph affordance; a leaf row shows none.
	tui.ctlHover, tui.mouseReporting = true, true
	tui.ctlHoverX, tui.ctlHoverY = box.Left, box.Top+1
	if el := tui.treeFoldHoverElement(box, display); el == nil {
		t.Fatal("expected the subtree hover affordance")
	}
	tui.ctlHoverY = box.Top + 1 + leafRow
	if el := tui.treeFoldHoverElement(box, display); el != nil {
		t.Fatal("a leaf row must carry no subtree affordance")
	}
	tui.ctlHover = false
	// A press on the control column hides the whole subtree: both
	// descendants leave the display.
	if !tui.toggleTreeControlAtClick(box.Left, box.Top+1) {
		t.Fatal("the press must toggle the subtree of parent-1")
	}
	if !tui.treeTab.subtreeCollapsed["parent-1"] {
		t.Fatal("expected parent-1 folded")
	}
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(display) != 1 {
		t.Fatalf("the folded subtree must hide every descendant, got %d rows", len(display))
	}
	tui.floatTreeControls(box, display)
	if !strings.HasPrefix(display[0].Text, sectionGlyphCollapsed+" ") {
		t.Fatalf("expected the collapsed subtree glyph, got %q", display[0].Text)
	}
	// The content fold stays independent: expanding the folded node's
	// content shows its own body while the subtree stays hidden.
	tui.toggleTreeNodeByName("parent-1")
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(display) != 3 {
		t.Fatalf("expected the node's own body under the folded subtree, got %d rows", len(display))
	}
	if len(tui.treeTab.rows) != 1 {
		t.Fatalf("the folded subtree must still show one node, got %d", len(tui.treeTab.rows))
	}
	// Unfolding restores the descendants and keeps the content expanded.
	if !tui.toggleTreeControlAtClick(box.Left, box.Top+1) {
		t.Fatal("the second press must unfold the subtree")
	}
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(display) != 5 {
		t.Fatalf("unfolding must restore the descendants, got %d rows", len(display))
	}
	if !tui.treeTab.expanded["parent-1"] {
		t.Fatal("unfolding must keep the content expansion")
	}
}

// TestTreeSubtreeControlFloats verifies the clamped subtree control row:
// with a node's header scrolled above the viewport top, the subtree glyph
// renders on the node's first visible display row, and a press there folds
// the node. See TheoryOfTreeSubtreeFold.
func TestTreeSubtreeControlFloats(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "parent-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram,
			Content: "head\n" + strings.Repeat("body line\n", 40) + "tail"},
		tree.WriteOp{Parent: "parent-1", Name: "child-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "child"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.treeTab.expanded = map[string]bool{"parent-1": true}
	tui.scrolls[0].Offset = 1
	tui.scrolls[0].Follow = false
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	display := tui.treeDisplay(treeContentWidth(box.Width()), panelStyle.BaseBG)
	rows := tui.treeTab.rows
	if len(rows) != 2 || !rows[0].subtree {
		t.Fatalf("expected the parent to carry the subtree control, got %+v", rows)
	}
	controlRow, visible := treeControlRow(rows[0], tui.scrolls[0].Offset, tui.tuiPaneHeight(0, box))
	if !visible || controlRow != 1 {
		t.Fatalf("expected the control clamped to the viewport top, got row %d visible=%v", controlRow, visible)
	}
	tui.floatTreeControls(box, display)
	if !strings.HasPrefix(display[controlRow].Text, sectionGlyphExpanded+" ") {
		t.Fatalf("expected the floated subtree glyph on the first visible row, got %q", display[controlRow].Text)
	}
	if !tui.toggleTreeControlAtClick(box.Left, box.Top+1) {
		t.Fatal("the press on the floated control must fold the subtree")
	}
	if !tui.treeTab.subtreeCollapsed["parent-1"] {
		t.Fatal("expected parent-1 folded")
	}
}

// TestTreeSubtreeFoldSuspendedWhileSearching verifies that an active
// search suspends the structural fold — matching paths must stay
// reachable — and that closing the search restores the folded subtree
// unchanged. See TheoryOfTreeSubtreeFold and TheoryOfTreeSearch.
func TestTreeSubtreeFoldSuspendedWhileSearching(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "parent-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
		tree.WriteOp{Parent: "parent-1", Name: "child-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "child"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.tabs.Expanded[0] = true
	tui.treeTab.subtreeCollapsed = map[string]bool{"parent-1": true}
	if display := tui.treeDisplay(80, panelStyle.BaseBG); len(display) != 1 {
		t.Fatalf("the folded subtree must render one row, got %d", len(display))
	}
	// The searching view walks the full tree and shows the matched child
	// with its ancestor, and no row claims the subtree control.
	tui.treeTab.searching = true
	for _, r := range "child" {
		tui.treeTab.searchBar.Insert(r)
	}
	tui.collectTreeSearchLocked("child")
	display := tui.treeDisplay(80, panelStyle.BaseBG)
	if len(display) != 2 {
		t.Fatalf("the search view must show the matched child and its ancestor, got %d rows", len(display))
	}
	for _, r := range tui.treeTab.rows {
		if r.subtree {
			t.Fatalf("the suspended fold must claim no subtree control, got %+v", r)
		}
	}
	// Closing the search restores the folded subtree.
	tui.closeTreeSearchLocked()
	if display := tui.treeDisplay(80, panelStyle.BaseBG); len(display) != 1 {
		t.Fatalf("closing the search must restore the folded subtree, got %d rows", len(display))
	}
}

// TestTreeFoldControlFloats verifies the fold control follows the
// content: with an expanded node's header row scrolled above the
// viewport top, the fold glyph renders on the node's first visible
// display row at the fold column, and a press there toggles the node.
// See TheoryOfTreeTab.
func TestTreeFoldControlFloats(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram,
			Content: "head\n" + strings.Repeat("body line\n", 40) + "tail"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.treeTab.expanded = map[string]bool{"wide-1": true}
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	// Scroll the header row (display row 0) above the viewport top.
	tui.scrolls[0].Offset = 1
	tui.scrolls[0].Follow = false
	paneHeight := tui.tuiPaneHeight(0, box)
	offset := taiui.ClampOffset(1, len(display), paneHeight)
	if offset != 1 {
		t.Fatalf("expected the viewport top at display row 1, got %d", offset)
	}
	align := tui.treeTab.align
	// The float rewrites the display rows in place: the viewport top
	// row — the node's first visible body row — carries the expand
	// glyph at the fold column.
	tui.floatTreeControls(box, display)
	options := taiui.DisplayWidthOptions()
	columnOf := func(line taiui.Line, fragment string) (int, bool) {
		idx := strings.Index(line.Text, fragment)
		if idx < 0 {
			return 0, false
		}
		return options.String(line.Text[:idx]), true
	}
	glyphCol, ok := columnOf(display[offset], sectionGlyphExpanded)
	if !ok || glyphCol != align.foldX {
		t.Fatalf("expected the floated expand glyph at fold column %d on row %d, got %d (line %q)",
			align.foldX, offset, glyphCol, display[offset].Text)
	}
	// A body row without a floated control keeps a blank fold column.
	if strings.Contains(display[offset+1].Text, sectionGlyphExpanded) {
		t.Fatalf("a body row without a float must keep a blank fold column, got %q", display[offset+1].Text)
	}
	// A press on the fold column at the viewport top toggles the node
	// whose control floats there.
	consumed := tui.toggleTreeControlAtClick(box.Left+align.foldX, box.Top+1)
	if !consumed || tui.treeTab.expanded["wide-1"] {
		t.Fatalf("a press on the floated control must collapse wide-1, got consumed=%v expanded=%v",
			consumed, tui.treeTab.expanded["wide-1"])
	}
}

// TestCollapseAllKeyDispatchesByFocus verifies the c key's dispatch:
// the Tree tab's focus folds the tree nodes, every other focus folds
// the Output tab's sections. See TheoryOfTreeTab and
// TheoryOfOutputControls.
func TestCollapseAllKeyDispatchesByFocus(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeHandoff, Author: tree.AuthorProgram, Content: "head\nbody"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	tui.toggleTreeNodeByName("wide-1")
	tui.mu.Unlock()

	// The Output tab's focus folds the output sections; the tree node
	// stays expanded.
	tui.mu.Lock()
	tui.tabs.Focus = 1
	tui.mu.Unlock()
	tui.handleKey("c")
	tui.mu.Lock()
	rows := len(tui.treeDisplay(120, panelStyle.BaseBG))
	tui.mu.Unlock()
	if rows != 3 {
		t.Fatalf("expected the tree node to stay expanded under the Output tab's focus, got %d rows", rows)
	}

	// The Tree tab's focus folds the tree nodes.
	tui.mu.Lock()
	tui.tabs.Focus = 0
	tui.mu.Unlock()
	tui.handleKey("c")
	tui.mu.Lock()
	rows = len(tui.treeDisplay(120, panelStyle.BaseBG))
	tui.mu.Unlock()
	if rows != 1 {
		t.Fatalf("expected the tree node folded under the Tree tab's focus, got %d rows", rows)
	}
}

// TestTreeSingleLineTruncatedExpands verifies the width-dependent
// expandability: a single-line node whose header truncates at the
// pane width carries the fold column's glyph, and pressing the fold
// column's cells on its header row expands the node to reveal the
// full line wrapped; a single-line node whose header fits carries a
// blank slot. The single-line fixture carries the usage type, whose
// type fragment holds no 'z': the assertion counts every z of the
// long node's content across the display rows after the header, and
// a fragment letter would pollute the count. See TheoryOfTreeTab.
func TestTreeSingleLineTruncatedExpands(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "long-1", Type: tree.TypeUser, Author: tree.AuthorUser,
			Content: strings.Repeat("z", 120)},
		tree.WriteOp{Parent: "root", Name: "short-1", Type: tree.TypeUsage, Author: tree.AuthorProgram,
			Content: "brief"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.scrolls[0].Offset = 0
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	rows := tui.treeTab.rows
	if len(rows) != 2 || !rows[0].expandable || rows[1].expandable {
		t.Fatalf("expected the truncated long-1 expandable and short-1 not, got %+v", rows)
	}
	// Pressing the fold column's cells on the truncated node's header
	// row expands it; the full line renders wrapped in the body rows.
	align := tui.treeTab.align
	foldLeft := box.Left + align.foldX
	if !tui.toggleTreeControlAtClick(foldLeft, box.Top+1+rows[0].startRow) {
		t.Fatal("the fold press must toggle long-1")
	}
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	body := ""
	for _, line := range display[1:] {
		if w := displaywidth.String(line.Text); w > contentWidth {
			t.Fatalf("a display row must not exceed the content width, got %d: %q", w, line.Text)
		}
		body += line.Text
	}
	if strings.Count(body, "z") != 120 {
		t.Fatalf("expansion must reveal the full single-line content, got %q", body)
	}
}

// TestTreeShowsAllLoops verifies that the display covers every goal
// loop: the walk starts at the tree root, so both loops' nodes render
// in the all projection, and the model projection keeps the matched
// nodes of every loop. The collapsed rows hide node names, so the
// assertions read the content previews. See TheoryOfTreeTab.
func TestTreeShowsAllLoops(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "loop-1", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "loop one"},
		tree.WriteOp{Parent: "loop-1", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task one"},
		tree.WriteOp{Parent: "loop-1", Name: "model-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "resp one"},
		tree.WriteOp{Parent: "root", Name: "loop-2", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "loop two"},
		tree.WriteOp{Parent: "loop-2", Name: "user-2", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task two"},
		tree.WriteOp{Parent: "loop-2", Name: "model-2", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "resp two"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	for _, want := range []string{"loop one", "task one", "loop two", "task two"} {
		found := false
		for _, line := range display {
			if strings.Contains(line.Text, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %q in the all projection, got %v", want, displayTexts(display))
		}
	}
	// The projection is set directly: the toolbar's cycle button is
	// the only production way to change it. See TheoryOfToolbars.
	tui.mu.Lock()
	tui.treeTab.mode = treeViewModel
	display = tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	for _, want := range []string{"resp one", "resp two"} {
		found := false
		for _, line := range display {
			if strings.Contains(line.Text, want) {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %q in the model projection, got %v", want, displayTexts(display))
		}
	}
}

// TestTreeStreamView verifies the stream projection: one flat row per
// node ordered by insert time, the attempt node's row carrying the
// jump marker, no indentation on any row, every row carrying the
// complete classification (category and type together, because the
// same type string may belong to different categories), and the left
// status stating the projection. See TheoryOfTreeTab and
// TheoryOfTabTitleStatus.
func TestTreeStreamView(t *testing.T) {
	tui := newTUIForTest()
	base := time.Now()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "user-1", Type: tree.TypeUser, Author: tree.AuthorUser, Content: "task", InsertTime: base.Add(3 * time.Second)},
		tree.WriteOp{Parent: "root", Name: "attempt-1", Type: tree.TypeAttempt, Author: tree.AuthorProgram, Content: "attempt 1 (1/3)", InsertTime: base},
		tree.WriteOp{Parent: "user-1", Name: "model-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "resp", InsertTime: base.Add(time.Second)},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	// The projection is set directly: the toolbar's cycle button is
	// the only production way to change it, and it advances one step
	// at a time. See TheoryOfToolbars.
	tui.mu.Lock()
	tui.treeTab.mode = treeViewStream
	display := tui.treeDisplay(120, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(display) != 3 {
		t.Fatalf("expected one flat row per node, got %d: %v", len(display), displayTexts(display))
	}
	// Chronological order by insert time.
	if !strings.Contains(display[0].Text, "attempt 1") {
		t.Fatalf("expected the earliest node first, got %v", displayTexts(display))
	}
	if !strings.Contains(display[1].Text, "resp") {
		t.Fatalf("expected the model node second, got %v", displayTexts(display))
	}
	if !strings.Contains(display[2].Text, "task") {
		t.Fatalf("expected the latest node last, got %v", displayTexts(display))
	}
	// The attempt row carries the jump marker.
	if !strings.Contains(display[0].Text, eventJumpMarker) {
		t.Fatalf("expected the jump marker on the attempt row, got %q", display[0].Text)
	}
	// Every row carries the complete classification: category and type
	// together.
	for i, want := range []struct{ cat, typ string }{
		{"structure", "attempt"},
		{"message", "model"},
		{"message", "user"},
	} {
		if !strings.Contains(display[i].Text, want.cat) || !strings.Contains(display[i].Text, want.typ) {
			t.Fatalf("row %d must carry category %q and type %q, got %q", i, want.cat, want.typ, display[i].Text)
		}
	}
	// No tree indentation on any row.
	for i, line := range display {
		if strings.HasPrefix(line.Text, " ") {
			t.Fatalf("stream rows must carry no indentation, row %d: %q", i, line.Text)
		}
	}
	if got := tui.treeStatus(); !strings.HasPrefix(got, "view stream") {
		t.Fatalf("unexpected projection status: %q", got)
	}
}

// TestTreeNarrowPaneDefaultsToStream verifies the width-driven
// projection default: when the pane's content column would be narrower
// than its structure column, the Tree tab renders the stream form —
// content follows the type fragment with no depth indent — so a small
// pane still shows the content; the v key overrides the default and
// starts from the form the pane renders; and a wide pane keeps the
// tree form. See TheoryOfTreeTab and TheoryOfTabTitleStatus.
func TestTreeNarrowPaneDefaultsToStream(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "loop-1", Type: tree.TypeLoop, Author: tree.AuthorProgram, Content: "loop"},
		tree.WriteOp{Parent: "loop-1", Name: "model-1", Type: tree.TypeModel, Author: tree.AuthorModel, Content: "readable"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr

	// A wide pane keeps the tree form: the model node indents under the
	// loop node.
	tui.mu.Lock()
	wide := tui.treeDisplay(200, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(wide) < 2 || !strings.HasPrefix(displayTexts(wide)[1], "  ") {
		t.Fatalf("wide pane must keep the tree indent, got %v", displayTexts(wide))
	}
	if got := tui.treeStatus(); !strings.HasPrefix(got, "view all") {
		t.Fatalf("wide pane status must state the chosen projection, got %q", got)
	}

	// A narrow pane whose content column would be narrower than its
	// structure column renders the stream form: no indent on any row,
	// and the content stays on the same row as the type fragment.
	tui.mu.Lock()
	narrow := tui.treeDisplay(40, panelStyle.BaseBG)
	tui.mu.Unlock()
	texts := displayTexts(narrow)
	if len(texts) != 2 {
		t.Fatalf("expected one flat row per node, got %d: %v", len(texts), texts)
	}
	for _, line := range narrow {
		if strings.HasPrefix(line.Text, " ") {
			t.Fatalf("narrow pane must use the stream form, got %q", line.Text)
		}
	}
	found := false
	for _, line := range narrow {
		if strings.Contains(line.Text, "readable") {
			found = true
		}
	}
	if !found {
		t.Fatalf("narrow pane must keep the content, got %v", texts)
	}
	if got := tui.treeStatus(); !strings.HasPrefix(got, "view stream") {
		t.Fatalf("narrow pane status must state the rendered projection, got %q", got)
	}

	// The v key overrides the width default, starting from the form the
	// pane renders: the first press lands on the all projection and the
	// tree form returns at the same narrow width.
	tui.cycleTreeView()
	if tui.treeTab.mode != treeViewAll {
		t.Fatalf("cycling from the stream default must land on all, got %d", tui.treeTab.mode)
	}
	tui.mu.Lock()
	narrow = tui.treeDisplay(40, panelStyle.BaseBG)
	tui.mu.Unlock()
	if len(narrow) < 2 || !strings.HasPrefix(displayTexts(narrow)[1], "  ") {
		t.Fatalf("an explicit choice must override the width default, got %v", displayTexts(narrow))
	}
}

// TestTreeHorizontalScroll verifies the left and right keys: they scroll
// the Tree pane's content column horizontally, leaving the structure
// prefix — the subtree control, the type fragment, and the fold slot —
// in place; the offset clamps to the widest content the display found,
// so the tail of a truncated header comes into view; and the keys are
// inert when another tab holds the focus. See TheoryOfTreeTab.
func TestTreeHorizontalScroll(t *testing.T) {
	tui := newTUIForTest()
	content := "HEAD-" + strings.Repeat("x", 120) + "-TAIL"
	tr, err := tree.New().Write("root", "long-1", tree.TypeUser, tree.AuthorUser, content)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.tabs.Focus = 0
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	if len(display) != 1 {
		t.Fatalf("expected one row, got %d", len(display))
	}
	before := display[0].Text
	if !strings.Contains(before, "…") || strings.Contains(before, "TAIL") {
		t.Fatalf("expected the header truncated before the tail, got %q", before)
	}
	hMax := tui.treeTab.hMax
	align := tui.treeTab.align
	tui.mu.Unlock()
	if hMax == 0 {
		t.Fatal("expected a horizontal scroll extent")
	}

	// The right key moves the content window by one step while the
	// structure prefix stays fixed.
	tui.handleKey("right")
	tui.mu.Lock()
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	offset := tui.treeTab.hOffset
	tui.mu.Unlock()
	if offset != treeHScrollStep {
		t.Fatalf("expected offset %d after one right press, got %d", treeHScrollStep, offset)
	}
	if display[0].Text == before {
		t.Fatalf("the right key must scroll the content, got %q", display[0].Text)
	}
	options := taiui.DisplayWidthOptions()
	headBefore, _ := treeSplitColumns(before, align.contentX, options)
	headAfter, _ := treeSplitColumns(display[0].Text, align.contentX, options)
	if headBefore != headAfter {
		t.Fatalf("the structure prefix must stay fixed, got %q and %q", headBefore, headAfter)
	}

	// The offset clamps to the widest content: repeated right presses
	// bring the tail into view and never scroll past it.
	for i := 0; i < 200; i++ {
		tui.handleKey("right")
	}
	tui.mu.Lock()
	display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	clamped := tui.treeTab.hOffset
	tui.mu.Unlock()
	if clamped != hMax {
		t.Fatalf("expected the offset clamped to %d, got %d", hMax, clamped)
	}
	if !strings.Contains(display[0].Text, "-TAIL") {
		t.Fatalf("expected the content tail at the clamp, got %q", display[0].Text)
	}

	// The left keys return to the first column, and another focus
	// ignores the keys.
	for i := 0; i < 200; i++ {
		tui.handleKey("left")
	}
	tui.mu.Lock()
	if tui.treeTab.hOffset != 0 {
		t.Fatalf("expected the offset back at 0, got %d", tui.treeTab.hOffset)
	}
	tui.tabs.Focus = 1
	tui.mu.Unlock()
	tui.handleKey("right")
	tui.mu.Lock()
	offset = tui.treeTab.hOffset
	tui.mu.Unlock()
	if offset != 0 {
		t.Fatalf("the right key must be inert outside the Tree tab's focus, got offset %d", offset)
	}
}

// TestTreeHorizontalScrollKeepsBody verifies that the horizontal offset
// windows only the one-line rows: an expanded node's wrapped body keeps
// its full text while the headers scroll, and body rows never blank out
// because of the offset. See TheoryOfTreeTab.
func TestTreeHorizontalScrollKeepsBody(t *testing.T) {
	tui := newTUIForTest()
	tr, err := tree.New().WriteAll(
		tree.WriteOp{Parent: "root", Name: "wide-1", Type: tree.TypeUser, Author: tree.AuthorUser,
			Content: "short\nbody line\n\n" + strings.Repeat("z", 120)},
		tree.WriteOp{Parent: "root", Name: "wide-2", Type: tree.TypeModel, Author: tree.AuthorModel,
			Content: "other-" + strings.Repeat("y", 120)},
	)
	if err != nil {
		t.Fatal(err)
	}
	tui.treeView = tr
	tui.mu.Lock()
	defer tui.mu.Unlock()
	tui.width, tui.height = 80, 25
	tui.tabs.Expanded[0] = true
	tui.tabs.Focus = 0
	tui.toggleTreeNodeByName("wide-1")
	box := tui.tabs.Boxes(tui.width, tui.height)[0]
	contentWidth := treeContentWidth(box.Width())
	display := tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	// The collapsed second node gives the pane its horizontal extent.
	if tui.treeTab.hMax == 0 {
		t.Fatal("expected a horizontal scroll extent")
	}
	// Three steps move the window past the short body line's width.
	for i := 0; i < 3; i++ {
		tui.treeTab.hOffset = min(tui.treeTab.hOffset+treeHScrollStep, tui.treeTab.hMax)
		display = tui.treeDisplay(contentWidth, panelStyle.BaseBG)
	}
	if tui.treeTab.hOffset <= 9 {
		t.Fatalf("expected the offset past the short body line's width, got %d", tui.treeTab.hOffset)
	}
	found := false
	for _, line := range display[1:] {
		if strings.Contains(line.Text, "body line") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the expanded body must keep its text under a horizontal offset, got %v", displayTexts(display))
	}
}
