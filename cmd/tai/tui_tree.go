package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/clipperhouse/displaywidth"
	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/reusee/tai/taiui"
	"github.com/reusee/tai/tree"
)

const TheoryOfTabTitleStatus = `
Tab title status theory (cmd/tai):
- A tab title's center carries only the tab's fixed name: Tree, Output,
  Logs, Record. Every mutable state of the tab — and the Output tab's
  model family — goes to the title row's left side, two cells from the
  box's left edge, so the name never moves while the state changes and
  the eye finds the state in one place.
- The left status is a sequence of key value segments joined with " / ":
  "view all / run 1 / loop 3 / attempt 2" on the Tree tab, "family gemini
  / state generating" on the Output tab, "count 3 / matches 5 / id 2" in
  the record browser — the matches segment appears while a global search's
  match list is the view. A segment whose state is unavailable is
  dropped, so the Tree tab reads "view all" alone when no loop is
  visible, and "run 1 / loop 3" alone when the visible entry sits under
  no attempt.
- The two leading cells stay untouched, keeping the title row's dim
  strike-through rule intact at the box edge. The status is an overlay
  element over the panel, derived per render like the input bar and
  the submit glyph.
- The status is clipped where the centered fixed name begins, so the
  name is never painted over; a row too narrow to hold both shows the
  name alone. The name wins because the tab's identity is what the
  reader navigates by, and the state is secondary detail. The same clip
  bounds the record browser's status press target, so what is drawn is
  what is pressed.
- The status per tab: the Tree tab shows the projection it renders and
  the run, loop, and attempt of its viewport's first entry — the node whose
  row range contains the pane's scroll offset, walked up to its run
  ancestor (a run-N node, number parsed from the name), loop ancestor (a
  loop-N node, number parsed from the name), and attempt ancestor (an
  attempt node, number parsed from its content). The run segment appears
  only in a goal session, whose tree nests its loops under run nodes; a
  plain session has no run ancestor and shows the loop segment alone. The
  Output tab shows the model family in use, then the request lifecycle:
  done, handoff, block processing, or generating. The family segment
  reads "family <family>", resolved from generators.ModelFamily, and is
  dropped when the family is empty. A tab with no mutable state, such as
  the Logs tab, carries no status.
`

const TheoryOfTreeTab = `
Tree tab theory (cmd/tai):
- The Tree tab renders the session tree pipeline.Run yields: setTree
  stores the latest *tree.Tree — the same tree the pipeline writes,
  never a separately maintained copy — and the display walks it
  depth-first from the root, so a goal's runs appear as run-N branches,
  each run's loops as loop-N branches under it, and the nodes of a plain
  session sit directly under the root. The walk always starts at the
  tree root, so every run's and loop's state is displayed: projections
  filter by type or author, never by run or loop, and no display path
  reduces the view to the current run or loop.
- The tab renders a projection of the tree, cycled with the v key or
  the Tree tab's toolbar button: all shows every node; summary the
  summary nodes; model the model-authored nodes; stream flattens the
  whole tree chronologically. The ancestor-based projections keep
  each shown node's ancestors (tree.Extract), so the outline stays
  readable. The projection and the viewport's run, loop, and attempt
  render as the tab title's left status, never in its center: the
  title's center stays the fixed name "Tree". See
  TheoryOfTabTitleStatus.
- The projection defaults to the stream form when the pane's content
  column would be narrower than its structure column — the depth
  indent plus the type fragment plus the fold column. On such a pane
  the tree form would spend every cell on the classification and hide
  the content, while the flat stream form starts the content right
  after the type fragment. An explicit cycle with the v key (or the
  toolbar button) overrides the width-driven default; when it starts
  from that default, the cycle advances to the projection after the
  stream form, so the first press lands where the user expects.
- The stream projection renders every node as one flat line, ordered
  by insert time — the chronological order the nodes were written —
  with no indentation, no fold column, and no expansion: the node's
  type fragment, the content's first non-blank line as the preview,
  the attempt node's jump marker, and the right-aligned time column,
  in the node's configured line color. Stream rows record expandable
  false, so the fold controls and double-click toggles are inert, while
  the click path still maps presses onto nodes.
- Every node renders one line by default: "{family emoji} {type first
  part} {type second part} {fold slot} first content line". The type
  text carries the complete classification in one column: the family
  emoji is keyed by the type's first part, and the second part follows
  the first after aligned whitespace in place of the "::" separator, so
  the second parts line up on every row at the same indent; the node
  name and author are secondary to the user: the collapsed row hides
  them and the expanded header reveals them after the fold column,
  alongside the full content below. A node
  is expandable when its content spans more than one line, or when its
  one-line header truncates at the pane width. A single press on the
  text is inert — it only records the pair — so reading never expands
  or folds a node by accident; the fold column is the single-press
  toggle path. Two presses at the same cell within
  treeDoubleClickWindow toggle the node: on any row of a collapsed node
  they reveal the full content, on an expanded node's header rows they
  fold it, so clicking inside a long expanded body never collapses it
  by accident, and Enter toggles the last multi-line node the same way.
  The pair resets after a toggle, and a press at a different cell or
  after the window starts a new pair, so a third press starts a new
  cycle. When
  expanded, the content starts on the row below the header: the
  expanded header drops the inline preview and carries the structural
  columns plus the name and author, and the body renders the full
  content, first line included, starting at the content column and
  wrapping at its width instead of truncating — breaking at space
  runs and hard-breaking unbreakable runs at cluster boundaries. The
  collapsed header stays the one-row index form, truncating at the
  pane edge; its ⤷ hint marks multi-line content, and a truncated
  single-line node is expandable through the fold column instead.
  Expandability always measures the collapsed form — the index row
  whose truncation hides content — because the expanded header
  carries no content. Content is normalized before every view:
  leading blank lines are dropped, because prompt constants
  conventionally begin with a newline after the Go raw-string
  backtick, so the preview, the ⤷ hint count, and the expanded body
  all derive from the first non-blank line and stay consistent.
- Block::summary nodes default to the expanded form, so a session's
  summaries read without a click. The toggle map stays the authority —
  an explicit collapse records false — and a node the map has never
  seen takes its type's default. A summary node whose content is a
  single line hides nothing, so it keeps the one-row index form.
- The tab is a five-column layout: the subtree control column (the
  pane's leftmost cells, carrying the structural fold glyph of every
  node with children; see TheoryOfTreeSubtreeFold), the type column
  (the depth indent plus the type fragment), the fold column, the
  content column, and the right-aligned time column. The fragment's
  prefix field — the family emoji plus the type's first part — pads to
  the widest visible prefix, so the second parts line up at every
  indent; the full fragment pads to the widest visible fragment across
  every indent level, and the fold column sits right of every type
  fragment, so the content column starts at one fixed display column
  on every row and never interleaves with the type column; the pad
  widths and the fold and content columns derive from the projected
  entries and the control column width.
- The fold column carries one fold slot per node on the header row:
  every expandable node shows the fold glyph ▾ while expanded and ▸
  while collapsed, and a node that is neither multi-line nor
  truncated — single-line content fitting the pane — carries a blank
  slot, so the content column stays aligned on every row. A press on
  the fold column's cells on a node's first display row toggles the
  node; the slot spans the fold glyph plus one adjacent cell — two
  terminal cells — so the press target is easy to hit and maps onto
  the rendered slot exactly. Pointing at the slot's cells renders the
  glyph reversed, the same affordance the Output tab's control column
  shows.
- The fold control follows the content: a node whose header row
  scrolled above the viewport top carries its fold glyph on its first
  visible display row — clamped to the viewport top — so an expanded
  node stays collapsible while scrolled, the same pinned-control rule
  the Output tab's control column follows (see TheoryOfOutputControls).
  The floating glyph replaces the row's fold column only when that
  column holds blank cells (a body row's leading indent), so it never
  overwrites content, and a pane too narrow for the content column
  carries no floating control. The render path and the fold-column
  press path share one clamped-row computation, so what is drawn is
  what is pressed.
- Every expansion of a node — a double-click on its text rows, a press
  on its fold control, or Enter on the last multi-line node — scrolls
  the view to the node's first display row, so the expanded content
  opens at its beginning. The
  scroll lives in toggleTreeNodeByName, the one method every expansion
  path routes through, so the invariant cannot regress; collapsing never
  scrolls.
- The c key folds the focused pane's structure: while the Tree tab holds
  the focus it folds the tab's own nodes the way the Output tab's c key
  folds its sections (see TheoryOfOutputControls), and every other focus
  folds the Output tab's sections. The first
  press snapshots the expanded nodes, folds every node to its
  one-line header, and anchors the view on the node that held the
  pane's top row before the fold, so the items the user was reading
  stay in view; the next press restores the snapshotted expansions,
  and an expanded node's content renders from the row below the
  header. A manual expand breaks the all-collapsed state, so the next
  press folds and re-snapshots again. Nodes that arrive after the
  snapshot keep their type's default — summary nodes return expanded,
  everything else collapsed.
- The left and right keys scroll the focused Tree pane horizontally:
  the offset is in display columns and windows the content column of
  the one-line rows the pane truncates — the headers and the stream
  previews — so the subtree control column, the depth indent, the type
  fragment, the fold slot, and the right-aligned time column stay
  fixed, and the controls a press reaches are the ones drawn. A
  windowed row whose content continues past the visible window ends
  with an ellipsis. Wrapped body rows keep their full text, because
  wrapping already fits them into the pane. The offset clamps to the
  widest windowed content the last display found, so the keys never
  scroll past the content. The offset belongs to the pane, not the
  node: one offset serves every windowed row, and only the focus gate
  — the Tree tab expanded and focused — admits the keys.
- Node lines carry no built-in role colors: the configured
  tui.tree_colors rules decide the foreground of every tree line —
  the first rule whose every non-empty field (type, author) matches
  the node wins, and no match keeps the default foreground. A rule's
  type field matches the node's full structured type ("event::usage")
  or its name segment ("usage"). The tab alternates the two background
  shades per node: all display lines of one node share one shade, and
  consecutive nodes alternate.
- Each node's first display line right-aligns the elapsed fragment
  ("+0:07") from the session start to the node's insert time; a pane
  too narrow for the timer omits it. A left press on the timer's own
  cells switches that node's time column to its concrete creation
  time ("2006-01-02 15:04:05"), and a second press returns the elapsed
  form: the elapsed fragment answers how long after the session start
  the node was written, the timestamp answers when. The toggle is per
  node and per pane, and the press must land on the timer's cells of
  the node's header row, so a press elsewhere on the row keeps the
  text's inert single-press contract. Both projections render the same
  time column, so the toggle reads alike in the tree and the stream
  forms. The creation time is the node's insert time, the moment the
  write was applied and the same value a merged or replayed subtree
  keeps (see tree.TheoryOfTree).
- The attempt structure node's line ends with the 👉 jump marker: a
  left press on the marker's cells jumps the Output tab to the output
  section that attempt wrote (see TheoryOfTUIOutputSections). Display
  records every node's row range, so a press maps onto the node the
  way the rows render.
- The tab auto-expands on the first consumed node and follows the
  tail; the unseen-dot, focus, and scroll semantics are the taiui tab
  machine's.
`

const TheoryOfTreeSubtreeFold = `
Tree tab subtree fold theory (cmd/tai):
- The subtree control column occupies the leftmost controlColumnWidth
  cells of every tree row, left of the depth indent. A node with children
  carries one control there: ▾ while its children show, ▸ while its whole
  subtree is hidden. A leaf carries blank cells, so the content column
  stays aligned on every row. The stream projection carries no subtree
  control: every row is flat, so folding would hide nothing the reader
  can see.
- The fold is structural: it hides the node's children and all their
  descendants. It is not the content fold, which hides one node's own body
  inside the header text (see TheoryOfTreeTab). The two states are
  recorded per node name and never mutate each other, so a node can show
  its own body while its subtree stays hidden, and unfolding restores the
  descendants with their own subtree folds and content expansions intact.
- The control follows the content: a node whose control row scrolled above
  the viewport top carries its glyph on its first visible display row,
  clamped to the viewport top. The render path and the press path share
  one clamped-row computation (treeControlRow), so what is drawn is what
  is pressed, and the glyph replaces the row's control cells only when
  they hold blank cells.
- A press on the control column's cells toggles the node's subtree; the
  press preempts the ordinary handling — the double-click content toggle
  and the attempt jump marker. Hovering the column on a control's row
  renders the glyph reversed, the affordance the content fold column and
  the Output tab's control column show (see TheoryOfOutputControls).
- Search suspends the fold: while the Tree pane's search is active with a
  non-empty keyword, the walk does not stop at folded nodes and the
  column paints no glyph, because the search view shows matching paths
  that must stay reachable. The fold state is never discarded, so closing
  the search restores the folded structure unchanged. See
  TheoryOfTreeSearch.
- The record browser's tree view shares the same render and press paths.
  See TheoryOfRecordBrowser.
`

// treeViewMode selects one projection of the session tree the Tree tab
// renders. The v key cycles the modes. See TheoryOfTreeTab.
type treeViewMode int

const (
	treeViewAll treeViewMode = iota

	treeViewSummary
	treeViewModel

	treeViewStream
	treeViewModeCount
)

var treeViewLabels = [...]string{"all", "summary", "model", "stream"}

// label renders the mode's display label. See TheoryOfTreeTab.
func (m treeViewMode) label() string {
	if int(m) < len(treeViewLabels) {
		return treeViewLabels[m]
	}
	return "all"
}

// predicate returns the node predicate of the mode; nil means every
// node. The summary mode selects by type and the model mode by
// author: the node's structured fields are the classification. See
// TheoryOfTreeTab.
func (m treeViewMode) predicate() func(*tree.Node) bool {
	switch m {
	case treeViewSummary:
		return func(n *tree.Node) bool { return n.Type == tree.TypeSummary }
	case treeViewModel:
		return func(n *tree.Node) bool { return n.Author == tree.AuthorModel }
	default:
		return nil
	}
}

// treeIndentWidth is the per-depth indent of the Tree tab's outline,
// in terminal cells. See TheoryOfTreeTab.
const treeIndentWidth = 2

// treeHScrollStep is the number of display columns one left or right key
// press scrolls the Tree pane's content column. See TheoryOfTreeTab.
const treeHScrollStep = 4

// treeCached caches one node's display lines keyed by the render
// parameters, so a frame re-renders only nodes that are new or
// repositioned; the global alignment and the expandability derived
// from it join the cached state, because a wider visible entry
// re-pads every cached sibling, and the time column's form joins it
// because a timer click changes one node's header text. The horizontal
// offset joins it because a scroll changes the content column's window,
// and the node's horizontal extent joins it so the display clamps the
// offset without recomputing. See TheoryOfTreeTab.
type treeCached struct {
	width         int
	depth         int
	shade         taiui.Color
	expanded      bool
	timerAbsolute bool
	align         treeAlignments
	hOffset       int
	hMax          int
	expandable    bool
	lines         []taiui.Line
}

// treeDoubleClickWindow is the maximum interval between two left
// presses at the same cell that counts as one double-click: the Tree
// pane's nodes, the Output tab's collapsed section rows, and the
// record browser's list entries all use it. See TheoryOfTreeTab and
// TheoryOfOutputControls.
const treeDoubleClickWindow = 400 * time.Millisecond

// treeRowRange maps one rendered node onto its display row range as
// recorded by the last treeDisplay, so a pointer press locates the
// node under the cursor. endRow is exclusive; the header is the
// first row, the row a press folds an expanded node through.
// Expandable records the node's expandability at the rendering width:
// multi-line content, or a header truncated at that width, so the
// fold column and the press paths share one fact. Subtree records that
// the row carries the subtree control — the node has children and the
// rendered projection shows structure and folds — so the subtree
// control column paints the node's subtree glyph on the node's control
// row. See TheoryOfTreeTab and TheoryOfTreeSubtreeFold.
type treeRowRange struct {
	name       string
	startRow   int
	endRow     int
	expandable bool
	subtree    bool
}

// treeControlRow returns the display row carrying the node's fold
// control for a viewport whose first display row is offset and whose
// height is paneHeight, and whether the control is on screen at all.
// The control follows the content: it renders on the node's first
// display row, clamped to the viewport top when that row scrolled
// above it, so an expanded node stays collapsible while scrolled. The
// render path and the fold-column press path share this computation,
// so what is drawn is what is pressed. See TheoryOfTreeTab.
func treeControlRow(r treeRowRange, offset, paneHeight int) (int, bool) {
	if r.startRow >= offset+paneHeight {
		// The node starts below the viewport: nothing to show.
		return 0, false
	}
	if r.startRow >= offset {
		// The header row is on screen: the glyph is in the header text.
		return r.startRow, true
	}
	if r.endRow > offset {
		// The header scrolled above the viewport top and the node has
		// visible rows: the control floats on the first visible row.
		return offset, true
	}
	// The node is entirely above the viewport: no control.
	return 0, false
}

// treePaneHitLocked reports whether a press falls inside the expanded
// Tree tab's content area, below its title row. The caller holds t.mu.
// See TheoryOfTreeTab.
func (t *TUI) treePaneHitLocked(x, y int) bool {
	idx := t.tabIndex(tabTree)
	if idx < 0 || idx >= len(t.tabs.Expanded) || !t.tabs.Expanded[idx] {
		return false
	}
	// The rendered box is the inset one while the pane searches, so the
	// press maps onto the rows the panel shows. See TheoryOfTreeSearch.
	box := t.tabRenderBox(idx, t.tabs.Boxes(t.width, t.height)[idx])
	return x >= box.Left && x < box.Right && y > box.Top && y < box.Bottom
}

// treeFloatGlyph replaces a display line's fold column with the fold
// glyph, reporting whether the replacement applied: the column must
// hold blank cells — a body row's leading indent — so the glyph never
// overwrites content and the display layout is preserved. The glyph
// is padded to the slot width with the given options, so the replaced
// span keeps its display width. A pane too narrow for the content
// column yields no replacement. See TheoryOfTreeTab.
func treeFloatGlyph(line taiui.Line, foldX, foldWidth int, glyph string, options displaywidth.Options) (taiui.Line, bool) {
	if foldX < 0 || foldX+foldWidth > len(line.Text) {
		return line, false
	}
	for i := 0; i < foldX+foldWidth; i++ {
		if line.Text[i] != ' ' {
			return line, false
		}
	}
	w := options.String(glyph)
	line.Text = line.Text[:foldX] + glyph + strings.Repeat(" ", foldWidth-w) + line.Text[foldX+foldWidth:]
	return line, true
}

// treeAlignments carries the global column geometry of the projected
// tree: the widest type prefix text and the widest type name across
// every visible node, the full type fragment width derived from them,
// and the fold and content columns derived from it and from the deepest
// indent. The columns are fixed across every row, so the content column
// never interleaves with the type column. See TheoryOfTreeTab.
type treeAlignments struct {
	maxDepth    int
	prefixWidth int
	nameWidth   int
	typeWidth   int
	foldX       int
	contentX    int
}

type treeTabState struct {
	mode treeViewMode
	// narrow records that the last render fell back to the stream form
	// because the pane's content column would be narrower than its
	// structure column: the left status states the rendered projection,
	// and the first explicit cycle starts from it. See TheoryOfTreeTab
	// and TheoryOfTabTitleStatus.
	narrow bool
	// modeExplicit records that the user chose the projection with the
	// v key, so the width-driven default never overrides an explicit
	// choice. See TheoryOfTreeTab.
	modeExplicit bool
	// paneIdx names the pane's layout index, so the shared tree
	// rendering and press paths read the pane's scroll state and tab
	// box where they live: the TUI's Tree pane keeps index 0, and the
	// record browser's tree pane takes its own index. See
	// TheoryOfTreeTab and TheoryOfRecordBrowser.
	paneIdx int
	// expanded records the content fold of each node: whether the
	// node's own body shows below its header. See TheoryOfTreeTab.
	expanded map[string]bool
	// subtreeCollapsed records the structural fold of each node:
	// whether the node's whole subtree — its children and all their
	// descendants — is hidden. A missing entry means the subtree
	// shows. It is independent of the content fold expanded carries:
	// the two states never mutate each other. See
	// TheoryOfTreeSubtreeFold.
	subtreeCollapsed map[string]bool
	seen             map[string]bool
	cache            map[string]treeCached
	rows             []treeRowRange
	align            treeAlignments
	// hOffset is the pane's horizontal scroll offset in display columns:
	// the leftmost content column the pane shows. hMax is the largest
	// offset the last display allowed. The left and right keys move
	// hOffset, and every render clamps it to hMax. See
	// TheoryOfTreeTab.
	hOffset int
	hMax    int
	// collapseAllSaved carries the nodes the last c-key fold had
	// expanded, so pressing the key again while every node is
	// collapsed restores them. Nil until the first fold. See
	// TheoryOfTreeTab.
	collapseAllSaved map[string]bool
	// timerAbsolute records the nodes whose time column a click switched
	// from the elapsed fragment to the node's concrete creation time. The
	// toggle is per node and per pane; a missing entry shows the elapsed
	// form. See TheoryOfTreeTab.
	timerAbsolute map[string]bool

	// Search state. See TheoryOfTreeSearch.
	searching   bool
	searchBar   taiui.InputBar
	searchTree  *tree.Tree
	searchNames map[string]bool
	matches     []treeMatch
	matchIndex  int
	// searchExpanded records the nodes the search auto-expanded
	// together with the expansion state each node had before, so a
	// node the keyword stops matching returns to its earlier state
	// instead of staying expanded. See TheoryOfTreeSearch.
	searchExpanded map[string]bool
}

// treeAlignmentsOf computes the alignments of the projected tree: the
// widest type prefix text and the widest type name across every visible
// node and every indent level, the full fragment width derived from
// them, and the fold and content columns derived from it, so the second
// parts line up at every indent and the content column starts right of
// every type fragment on every row. See TheoryOfTreeTab.
func treeAlignmentsOf(tr *tree.Tree, options displaywidth.Options) treeAlignments {
	align := treeAlignments{}
	var walk func(n *tree.Node, depth int)
	walk = func(n *tree.Node, depth int) {
		align.maxDepth = max(align.maxDepth, depth)
		align.prefixWidth = max(align.prefixWidth, options.String(treeTypePrefixText(n)))
		align.nameWidth = max(align.nameWidth, options.String(n.Type.Name()))
		for _, c := range n.Children() {
			walk(c, depth+1)
		}
	}
	for _, c := range tr.Root().Children() {
		walk(c, 0)
	}
	// Every type fragment spans the prefix field, one separator space,
	// and the name; every fragment of the projected tree pads to the
	// widest of them, so the fold column sits right of every fragment.
	align.typeWidth = align.prefixWidth + 1 + align.nameWidth
	// The subtree control column occupies the pane's leftmost cells on
	// every row, so the structure columns start right of it. See
	// TheoryOfTreeSubtreeFold.
	align.foldX = controlColumnWidth + treeIndentWidth*align.maxDepth + align.typeWidth + 1
	align.contentX = align.foldX + treeFoldSlotWidth(options) + 1
	return align
}

// treeFoldSlotWidth returns the display width of one fold slot: the
// fold glyph plus one adjacent clickable cell, so the slot spans two
// terminal cells and the press target is easy to hit. The header
// text, the float replacement, and the fold-column hit test derive
// from it, so what is drawn is what is pressed. See TheoryOfTreeTab.
func treeFoldSlotWidth(options displaywidth.Options) int {
	return options.String(treeFoldGlyph(false)) + 1
}

// treeFoldSlot returns the header text of one expandable node's fold
// slot: the fold glyph padded to the slot width, so the slot spans
// the glyph plus one adjacent clickable cell. See TheoryOfTreeTab.
func treeFoldSlot(expanded bool, options displaywidth.Options) string {
	w := treeFoldSlotWidth(options)
	glyph := treeFoldGlyph(expanded)
	return glyph + strings.Repeat(" ", w-options.String(glyph))
}

// treeSplitColumns splits text before the first cluster that crosses the
// display column col: the head holds the leading columns and the tail the
// rest. A col at or beyond the text's width yields the whole text as the
// head and an empty tail. See TheoryOfTreeTab.
func treeSplitColumns(text string, col int, options displaywidth.Options) (head, tail string) {
	if col <= 0 {
		return "", text
	}
	iter := graphemes.FromString(text)
	width := 0
	cut := 0
	for iter.Next() {
		cluster := iter.Value()
		w := options.String(cluster)
		if width+w > col {
			break
		}
		width += w
		cut += len(cluster)
	}
	return text[:cut], text[cut:]
}

// attemptNumberOf parses the attempt number from an attempt node's
// content ("attempt 3"). See TheoryOfTreeTab.
func attemptNumberOf(content string) (int, bool) {
	var num int
	if _, err := fmt.Sscanf(content, "attempt %d", &num); err == nil {
		return num, true
	}
	return 0, false
}

// treeWindowText returns the display window [offset, offset+width) of
// text, truncated with a trailing ellipsis when the text continues past
// the window, so the result fits width. See TheoryOfTreeTab.
func treeWindowText(text string, offset, width int, options displaywidth.Options) string {
	if width < 1 {
		return ""
	}
	if offset > 0 {
		_, text = treeSplitColumns(text, offset, options)
	}
	return displaywidth.TruncateString(text, width, "…")
}

// paneScrollLocked returns the scroll state of the tab at idx, or nil
// when the TUI carries no layout state for it (a TUI built directly as a
// struct literal in tests). Callers treat nil as a zero state, so the
// pane arithmetic degrades to offset 0 instead of panicking while the
// pane's content still renders and its presses still resolve. See
// TheoryOfTUI.
func (t *TUI) paneScrollLocked(idx int) *taiui.ScrollState {
	if idx < 0 || idx >= len(t.scrolls) {
		return nil
	}
	return &t.scrolls[idx]
}

// treeContentLines returns the node's content as lines with leading
// blank lines dropped: prompt constants often begin with a newline
// after the Go raw-string backtick, and a blank first line must not
// hide the content from the preview, the fold hint, or the expanded
// body. See TheoryOfTreeTab.
func treeContentLines(n *tree.Node) []string {
	lines := strings.Split(strings.TrimRight(n.Content, "\n"), "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	return lines[i:]
}

// treeBodyLines returns the node's content lines after the first
// non-blank one: the body a collapsed node hides. Content with no
// line beyond the first yields no body. See TheoryOfTreeTab.
func treeBodyLines(n *tree.Node) []string {
	lines := treeContentLines(n)
	if len(lines) <= 1 {
		return nil
	}
	return lines[1:]
}

// treeFirstLine returns the node's first non-blank content line;
// empty or blank-leading content yields "". The expanded body starts
// from this line, so the content begins on the row below the header.
// See TheoryOfTreeTab.
func treeFirstLine(n *tree.Node) string {
	lines := treeContentLines(n)
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

// treeNodeExpandable reports whether the node hides a multi-line body
// behind its one-line header. See TheoryOfTreeTab.
func treeNodeExpandable(n *tree.Node) bool {
	return len(treeBodyLines(n)) > 0
}

// treeHeaderText renders the node's header text: the subtree control
// column's cells, the depth indent, the type fragment padded to the
// widest type fragment, the fold slot at the global fold column, and —
// collapsed only — the first non-blank content line as the index preview
// with the ⤷ more-lines hint on multi-line content. The node name and
// author are secondary to the user and hidden while collapsed; the
// expanded header reveals them after the fold column and drops the
// preview, so the content starts on the row below the header. The jump
// marker on an attempt node stays on the header. The type fragments, the
// fold column, and the content column align globally across every indent
// level, so the content column starts at one fixed display column on
// every row. See TheoryOfTreeTab and TheoryOfTreeSubtreeFold.
func treeHeaderText(n *tree.Node, depth int, expanded bool, slot string, options displaywidth.Options, align treeAlignments) string {
	typ := treeNodeTypeText(n, align, options)
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", controlColumnWidth+treeIndentWidth*depth))
	b.WriteString(typ)
	if pad := align.typeWidth - options.String(typ); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
	// The fold slot sits at the global fold column on every row, so a
	// shallower row carries the extra spacing its smaller indent
	// leaves. See TheoryOfTreeTab.
	if pad := align.foldX - (controlColumnWidth + treeIndentWidth*depth + align.typeWidth); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
	b.WriteString(slot)
	b.WriteString(" ")
	if expanded {
		// The name and author are secondary to the user: hidden while
		// collapsed, revealed on expansion. See TheoryOfTreeTab.
		b.WriteString(n.Name)
		b.WriteString(" ")
		b.WriteString(string(n.Author))
	} else {
		if first := treeFirstLine(n); first != "" {
			b.WriteString(first + " ")
		}
		if body := treeBodyLines(n); len(body) > 0 {
			b.WriteString(fmt.Sprintf("⤷ %d more lines", len(body)))
		}
	}
	text := strings.TrimRight(b.String(), " ")
	if n.Type == tree.TypeAttempt {
		text += " " + eventJumpMarker
	}
	return text
}

// treeTypePrefixText renders the node's type prefix text: the family
// emoji followed by the type's first part. The header alignment pads
// this field to the widest visible prefix, so every type's second part
// starts at the same column on rows of the same indent. See
// TheoryOfTreeTab.
func treeTypePrefixText(n *tree.Node) string {
	return n.Type.Emoji() + " " + n.Type.Prefix()
}

// treeNodeTypeText renders the node's type fragment: the type prefix
// text padded to the global prefix column, then the type's second part,
// so the second parts line up with whitespace in place of the "::"
// separator the type string carries. One fragment carries the complete
// classification, so no separate category column exists. See
// TheoryOfTreeTab.
func treeNodeTypeText(n *tree.Node, align treeAlignments, options displaywidth.Options) string {
	prefix := treeTypePrefixText(n)
	var b strings.Builder
	b.WriteString(prefix)
	if pad := align.prefixWidth - options.String(prefix); pad > 0 {
		b.WriteString(strings.Repeat(" ", pad))
	}
	b.WriteString(" ")
	b.WriteString(n.Type.Name())
	return b.String()
}

// treeLineColor maps a node to its display color: the configured
// tui.tree_colors rules decide it, first match wins. A rule applies when
// every non-empty field — type, author — matches the node, and a rule's
// type field matches the node's full structured type or its name
// segment; an empty rule list and no match keep the default foreground.
// See TheoryOfTreeTab.
func treeLineColor(n *tree.Node) taiui.Color {
	for _, rule := range treeColorRules {
		if rule.nodeType != "" && rule.nodeType != string(n.Type) && rule.nodeType != n.Type.Name() {
			continue
		}
		if rule.author != "" && rule.author != string(n.Author) {
			continue
		}
		return rule.color
	}
	return taiui.NoColor
}

// formatTreeElapsed renders an elapsed duration as a stopwatch
// fragment: "+0:07" under an hour, "+1:02:03" beyond it. The Tree tab's
// node rows and the Output tab's processing hint render the same
// fragment, so both stopwatches read alike. See TheoryOfTreeTab and
// TheoryOfTUIBlockProcessing.
func formatTreeElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int64(d / time.Second)
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	secs := seconds % 60
	if hours > 0 {
		return fmt.Sprintf("+%d:%02d:%02d", hours, minutes, secs)
	}
	return fmt.Sprintf("+%d:%02d", minutes, secs)
}

// formatTreeTime renders a node's creation time as the concrete local
// timestamp the timer click reveals: "2006-01-02 15:04:05". The elapsed
// fragment answers how long after the session start the node was written,
// and the timestamp answers when. See TheoryOfTreeTab.
func formatTreeTime(t time.Time) string {
	return t.Local().Format("2006-01-02 15:04:05")
}

// treeTimerText returns the text of one node's right-aligned time column:
// the elapsed fragment, or — after a click on the timer — the node's
// concrete creation time. Both projections render this column, so the
// toggle reads alike in the tree and the stream forms. See
// TheoryOfTreeTab.
func (t *TUI) treeTimerText(n *tree.Node, elapsed time.Duration) string {
	if t.treeTab.timerAbsolute[n.Name] {
		return formatTreeTime(n.InsertTime)
	}
	return formatTreeElapsed(elapsed)
}

func (t *TUI) setTree(tr *tree.Tree) {
	if tr == nil {
		return
	}
	t.mu.Lock()
	if t.treeTab.expanded == nil {
		t.treeTab.expanded = make(map[string]bool)
	}
	if t.treeTab.seen == nil {
		t.treeTab.seen = make(map[string]bool)
	}
	// Every node the map has never seen takes its type's default
	// expansion state: block::summary nodes start expanded, so a
	// session's summaries read without a click. See TheoryOfTreeTab.
	t.seedTreeExpansions(tr.Root())
	consumed := 0
	for _, n := range tr.Filter(func(n *tree.Node) bool { return n.Type.Prefix() == "event" }) {
		if t.treeTab.seen[n.Name] {
			continue
		}
		t.treeTab.seen[n.Name] = true
		consumed++
	}
	// Finish nodes carry the model output's finish reason: each new
	// one ends the request's generating hint. See TheoryOfTreeTab.
	for _, n := range tr.ByType(tree.TypeFinish) {
		if t.treeTab.seen[n.Name] {
			continue
		}
		t.treeTab.seen[n.Name] = true
		consumed++
		t.generating = false
	}
	// Attempt nodes are structure nodes, outside the event family:
	// each new one opens the output section its attempt's streamed
	// content will fill. See TheoryOfTUIOutputSections.
	for _, n := range tr.ByType(tree.TypeAttempt) {
		if t.treeTab.seen[n.Name] {
			continue
		}
		t.treeTab.seen[n.Name] = true
		consumed++
		if num, ok := attemptNumberOf(n.Content); ok {
			t.pendingOwner = &outputSectionOwner{attempt: num}
		}
	}
	if consumed > 0 {
		// The scroll-state update is a best-effort follow flag, so a
		// TUI built without its layout state (direct struct
		// construction in tests) still consumes the tree. See
		// TheoryOfTUI.
		idx := t.tabIndex(tabTree)
		if t.tabs.AutoExpand(idx) && idx >= 0 && idx < len(t.scrolls) {
			t.scrolls[idx].Follow = true
		}
	}
	t.treeView = tr
	t.mu.Unlock()
	t.notify()
}

// seedTreeExpansions gives each newly seen node its type's default
// expansion state: block::summary nodes start expanded, so a session's
// summaries read without a click, and every other type starts collapsed.
// The toggle map stays the authority afterward — an explicit collapse
// records false — so a user's toggle is never overridden. See
// TheoryOfTreeTab.
func (t *TUI) seedTreeExpansions(n *tree.Node) {
	if _, ok := t.treeTab.expanded[n.Name]; !ok && n.Type == tree.TypeSummary {
		t.treeTab.expanded[n.Name] = true
	}
	for _, c := range n.Children() {
		t.seedTreeExpansions(c)
	}
}

// cycleTreeView advances the Tree tab's projection to the next mode,
// so the user can inspect the tree's internal representation — all
// nodes, only the summaries, only the model's nodes, or the flat
// chronological stream. See TheoryOfTreeTab.
func (t *TUI) cycleTreeView() {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The first explicit cycle starts from the projection the pane
	// actually renders: when the width-driven default put the pane on
	// the stream form, the cycle advances from there, so the next
	// projection is the one after stream. See TheoryOfTreeTab.
	if !t.treeTab.modeExplicit && t.treeTab.narrow {
		t.treeTab.mode = treeViewStream
	}
	t.treeTab.mode = (t.treeTab.mode + 1) % treeViewModeCount
	t.treeTab.modeExplicit = true
}

// treeStatus renders the Tree tab's left status: the projection the pane
// renders and the loop and attempt of its viewport's first entry, as key
// value segments. See TheoryOfTabTitleStatus.
func (t *TUI) treeStatus() string {
	mode := t.treeTab.mode
	if t.treeTab.narrow {
		mode = treeViewStream
	}
	return statusText("view "+mode.label(), t.treeTitleStatus())
}

func (t *TUI) treeDisplay(contentWidth int, base taiui.Color) []taiui.Line {
	tr := t.treeView
	if tr == nil {
		return nil
	}
	searching := t.treeTab.searching && t.treeTab.searchBar.Line() != ""
	// While searching, the walk reads the filtered tree (the match
	// set plus ancestors, or the flat stream match list), so matched
	// nodes' full paths stay visible. See TheoryOfTreeSearch.
	if searching {
		if t.treeTab.mode == treeViewStream {
			if t.treeTab.searchTree != nil {
				tr = t.treeTab.searchTree
			}
			return t.treeStreamDisplayWith(contentWidth, base, tr, true)
		}
		if t.treeTab.searchTree != nil {
			tr = t.treeTab.searchTree
		}
	}
	// The stream projection bypasses the walk: every node renders as
	// one flat chronological line.
	if t.treeTab.mode == treeViewStream {
		return t.treeStreamDisplay(contentWidth, base)
	}
	if t.treeTab.mode != treeViewAll && t.treeTab.searchTree == nil {
		tr = tr.Extract(t.treeTab.mode.predicate())
	}
	options := taiui.DisplayWidthOptions()
	align := treeAlignmentsOf(tr, options)
	// The width-driven default: when the pane's content column would
	// be narrower than its structure column, the tree form spends
	// every cell on the classification and hides the content, while
	// the flat stream form starts the content right after the type
	// fragment. An explicit cycle with the v key always wins. See
	// TheoryOfTreeTab.
	narrow := !t.treeTab.modeExplicit &&
		contentWidth-align.contentX < align.contentX
	t.treeTab.narrow = narrow
	if narrow {
		if searching {
			return t.treeStreamDisplayWith(contentWidth, base, tr, true)
		}
		return t.treeStreamDisplay(contentWidth, base)
	}
	alt := taiui.AltBG(base)
	t.treeTab.align = align
	// A folded node hides its whole subtree: the walk stops there, so no
	// descendant renders and no descendant records a press row. The
	// search view shows matching paths, which must stay reachable, so it
	// suspends the fold and the control column paints no glyph there.
	// See TheoryOfTreeSubtreeFold.
	folding := !searching
	var out []taiui.Line
	hMax := 0
	build := func() {
		out = out[:0]
		t.treeTab.rows = t.treeTab.rows[:0]
		hMax = 0
		index := 0
		var walk func(n *tree.Node, depth int)
		walk = func(n *tree.Node, depth int) {
			shade := base
			if index%2 == 1 {
				shade = alt
			}
			index++
			lines, expandable, nodeHMax := t.treeNodeLines(n, depth, shade, contentWidth, options, align)
			hMax = max(hMax, nodeHMax)
			start := len(out)
			out = append(out, lines...)
			children := n.Children()
			t.treeTab.rows = append(t.treeTab.rows, treeRowRange{
				name: n.Name, startRow: start, endRow: len(out),
				expandable: expandable,
				subtree:    folding && len(children) > 0,
			})
			if folding && t.treeTab.subtreeCollapsed[n.Name] {
				return
			}
			for _, c := range children {
				walk(c, depth+1)
			}
		}
		for _, c := range tr.Root().Children() {
			walk(c, 0)
		}
	}
	build()
	// The horizontal offset clamps against the content the display
	// found, so the keys never scroll past the widest row; content that
	// shrank under the offset rebuilds the display at the clamped
	// offset. See TheoryOfTreeTab.
	if t.treeTab.hOffset > hMax {
		t.treeTab.hOffset = hMax
		build()
	}
	t.treeTab.hMax = hMax
	return out
}

func (t *TUI) treeStreamDisplay(contentWidth int, base taiui.Color) []taiui.Line {
	return t.treeStreamDisplayWith(contentWidth, base, t.treeView, false)
}

// treeStreamDisplayWith renders the flat stream projection, optionally
// restricted to the search match set. Search matches are already
// ordered by insert time in searchTree, but the flat stream sort is
// reapplied so the two paths share one renderer. See TheoryOfTreeTab
// and TheoryOfTreeSearch.
func (t *TUI) treeStreamDisplayWith(contentWidth int, base taiui.Color, tr *tree.Tree, matchedOnly bool) []taiui.Line {
	if tr == nil {
		return nil
	}
	alt := taiui.AltBG(base)
	options := taiui.DisplayWidthOptions()
	align := treeAlignmentsOf(tr, options)
	t.treeTab.align = align
	var nodes []*tree.Node
	var walk func(n *tree.Node)
	walk = func(n *tree.Node) {
		if n.Type != tree.TypeRoot {
			if !matchedOnly || t.treeTab.searchNames[n.Name] {
				nodes = append(nodes, n)
			}
		}
		for _, c := range n.Children() {
			walk(c)
		}
	}
	walk(tr.Root())
	slices.SortStableFunc(nodes, func(a, b *tree.Node) int {
		return a.InsertTime.Compare(b.InsertTime)
	})
	var out []taiui.Line
	hMax := 0
	build := func() {
		out = out[:0]
		t.treeTab.rows = t.treeTab.rows[:0]
		hMax = 0
		for i, n := range nodes {
			shade := base
			if i%2 == 1 {
				shade = alt
			}
			elapsed := time.Duration(0)
			if n.InsertTime.After(t.startTime) {
				elapsed = n.InsertTime.Sub(t.startTime)
			}
			timerText := t.treeTimerText(n, elapsed)
			lines, nodeHMax := treeStreamNodeLines(n, timerText, shade, contentWidth, options, align, t.treeTab.hOffset)
			hMax = max(hMax, nodeHMax)
			start := len(out)
			out = append(out, lines...)
			t.treeTab.rows = append(t.treeTab.rows, treeRowRange{
				name: n.Name, startRow: start, endRow: len(out), expandable: false,
			})
		}
	}
	build()
	// The horizontal offset clamps against the content the display
	// found; content that shrank under the offset rebuilds the display
	// at the clamped offset. See TheoryOfTreeTab.
	if t.treeTab.hOffset > hMax {
		t.treeTab.hOffset = hMax
		build()
	}
	t.treeTab.hMax = hMax
	return out
}

// treeStreamNodeLines renders one stream row: the node's type fragment
// — its second part aligned like the tree rows — the content's first
// non-blank line as the preview, and the attempt node's jump marker,
// truncated to the pane width with the time column right-aligned — the
// same timer layout the tree rows render, in the form the node's timer
// currently takes. The row carries the node's configured line color.
// The horizontal offset shifts the preview within its content column,
// leaving the type fragment and the timer fixed, and the returned count
// is the row's horizontal extent beyond the visible content column. See
// TheoryOfTreeTab.
func treeStreamNodeLines(n *tree.Node, timerText string, shade taiui.Color, contentWidth int, options displaywidth.Options, align treeAlignments, hOffset int) ([]taiui.Line, int) {
	prefix := treeNodeTypeText(n, align, options)
	content := treeFirstLine(n)
	if n.Type == tree.TypeAttempt {
		if content != "" {
			content += " "
		}
		content += eventJumpMarker
	}
	row := prefix
	if content != "" {
		row = prefix + " " + content
	}
	timerWidth := options.String(timerText)
	timerZone := timerWidth + 1
	wrapWidth := max(contentWidth, 1)
	withTimer := wrapWidth > timerZone
	limit := wrapWidth
	if withTimer {
		limit = wrapWidth - timerZone
	}
	hMax := 0
	text := displaywidth.TruncateString(row, limit, "…")
	if contentAvail := limit - options.String(prefix) - 1; content != "" && contentAvail >= 1 {
		hMax = max(options.String(content)-contentAvail, 0)
		text = prefix + " " + treeWindowText(content, hOffset, contentAvail, options)
		if options.String(text) > limit {
			text = displaywidth.TruncateString(text, limit, "…")
		}
	}
	if withTimer {
		pad := wrapWidth - timerWidth - options.String(text)
		if pad < 1 {
			pad = 1
		}
		text += strings.Repeat(" ", pad) + timerText
	}
	return []taiui.Line{{
		Text:    text,
		Color:   treeLineColor(n),
		BGColor: shade,
	}}, hMax
}

func (t *TUI) treeNodeLines(n *tree.Node, depth int, shade taiui.Color, contentWidth int, options displaywidth.Options, align treeAlignments) ([]taiui.Line, bool, int) {
	expanded := t.treeTab.expanded[n.Name]
	timerAbsolute := t.treeTab.timerAbsolute[n.Name]
	hOffset := t.treeTab.hOffset
	if c, ok := t.treeTab.cache[n.Name]; ok &&
		c.width == contentWidth && c.depth == depth && c.shade == shade && c.expanded == expanded &&
		c.timerAbsolute == timerAbsolute && c.align == align && c.hOffset == hOffset {
		return c.lines, c.expandable, c.hMax
	}
	elapsed := time.Since(t.startTime)
	if !n.InsertTime.After(t.startTime) {
		elapsed = 0
	} else {
		elapsed = n.InsertTime.Sub(t.startTime)
	}
	color := treeLineColor(n)
	foldWidth := treeFoldSlotWidth(options)
	blankSlot := strings.Repeat(" ", foldWidth)
	wrapWidth := max(contentWidth, 1)
	timerText := t.treeTimerText(n, elapsed)
	timerWidth := options.String(timerText)
	timerZone := timerWidth + 1

	// Expandability measures the collapsed one-line form at the width
	// the collapsed row renders into: the expanded header carries no
	// content, so its own truncation says nothing about hidden
	// content. The blank slot's width equals the glyph's, so the
	// measurement holds for either slot. See TheoryOfTreeTab.
	collapsedHeader := treeHeaderText(n, depth, false, blankSlot, options, align)
	first := treeFirstLine(n)
	bodyBase := treeBodyLines(n)
	measureWidth := wrapWidth
	if wrapWidth > timerZone {
		measureWidth = wrapWidth - timerZone
	}
	expandable := treeNodeExpandable(n) ||
		(options.String(collapsedHeader) > measureWidth && first != "")
	// The expansion state applies only to an expandable node: a seeded
	// default (block::summary starts expanded) on a single-line,
	// untruncated node keeps the collapsed index form, which already
	// shows the whole content. See TheoryOfTreeTab.
	effectiveExpanded := expanded && expandable
	slot := blankSlot
	if expandable {
		slot = treeFoldSlot(effectiveExpanded, options)
	}
	header := collapsedHeader
	if expandable {
		header = treeHeaderText(n, depth, effectiveExpanded, slot, options, align)
	}
	var body []string
	if effectiveExpanded && first != "" {
		// The content starts on the row below the header: the body
		// carries the full content, first line included. See
		// TheoryOfTreeTab.
		body = append(body, first)
		body = append(body, bodyBase...)
	}
	lines := make([]taiui.Line, 0, 1+len(body))
	// The header renders in limit columns, and the time column — when
	// the pane has room for it — occupies the timer zone at the right
	// edge. The left and right keys scroll only the content column: the
	// structure prefix, the fold slot, and the timer stay fixed, so the
	// controls a press reaches are the ones drawn. See
	// TheoryOfTreeTab.
	withTimer := wrapWidth > timerZone
	limit := wrapWidth
	if withTimer {
		limit = wrapWidth - timerZone
	}
	hMax := 0
	text := displaywidth.TruncateString(header, limit, "…")
	if contentAvail := limit - align.contentX; contentAvail >= 1 {
		head, tail := treeSplitColumns(header, align.contentX, options)
		hMax = max(options.String(tail)-contentAvail, 0)
		text = head + treeWindowText(tail, hOffset, contentAvail, options)
		if options.String(text) > limit {
			text = displaywidth.TruncateString(text, limit, "…")
		}
	}
	if withTimer {
		pad := wrapWidth - timerWidth - options.String(text)
		if pad < 1 {
			pad = 1
		}
		text += strings.Repeat(" ", pad) + timerText
	}
	lines = append(lines, taiui.Line{
		Text:    text,
		Color:   color,
		BGColor: shade,
	})
	// Body lines start at the content column: preview and body share
	// one fixed content column, right of the fold column. A pane too
	// narrow for the content column clamps the pad, so a row never
	// exceeds the pane width. Wrapped body rows keep their full text
	// under a horizontal offset, because wrapping already fits them
	// into the pane. See TheoryOfTreeTab.
	bodyPad := min(align.contentX, max(wrapWidth-1, 0))
	bodyWrapWidth := max(wrapWidth-bodyPad, 1)
	bodyIndent := strings.Repeat(" ", bodyPad)
	for _, line := range body {
		wrapped := taiui.WrapLinesColored([]taiui.Line{{Text: line, Color: color, BGColor: shade}}, bodyWrapWidth)
		for _, w := range wrapped {
			lines = append(lines, taiui.Line{
				Text:    bodyIndent + w.Text,
				Color:   w.Color,
				BGColor: w.BGColor,
			})
		}
	}
	if t.treeTab.cache == nil {
		t.treeTab.cache = make(map[string]treeCached)
	}
	t.treeTab.cache[n.Name] = treeCached{
		width: contentWidth, depth: depth, shade: shade, expanded: expanded,
		timerAbsolute: timerAbsolute, align: align, hOffset: hOffset, hMax: hMax,
		expandable: expandable, lines: lines,
	}
	return lines, expandable, hMax
}

// treeNodeAtRow returns the node whose recorded row range contains
// row, as recorded by the last display; a row outside every range
// returns nil. See TheoryOfTreeTab.
func (t *TUI) treeNodeAtRow(row int) *tree.Node {
	if t.treeView == nil {
		return nil
	}
	for _, r := range t.treeTab.rows {
		if row >= r.startRow && row < r.endRow {
			if n, ok := t.treeView.Node(r.name); ok {
				return n
			}
		}
	}
	return nil
}

// toggleTreeNodeAtRow toggles the expansion of the expandable node
// whose row range contains row: any row of a collapsed node expands
// it, and the header row of an expanded node collapses it, so
// clicking inside a long expanded body never collapses it by
// accident. A non-expandable row — a stream row, or a single-line
// node fitting the pane — is inert. See TheoryOfTreeTab.
func (t *TUI) toggleTreeNodeAtRow(row int) {
	for _, r := range t.treeTab.rows {
		if row < r.startRow || row >= r.endRow {
			continue
		}
		if !r.expandable {
			return
		}
		if t.treeTab.expanded[r.name] && row > r.startRow {
			// A body row of an expanded node: inert, so reading inside
			// an expanded body never folds it.
			return
		}
		t.toggleTreeNodeByName(r.name)
		return
	}
}

// toggleTreeNodeByName flips one node's expansion, lazily creating
// the expansion map, because a click can arrive before any setTree
// call initialized it. Expanding the node scrolls the view to its
// first display row, so the expanded content opens at its beginning;
// every expansion path routes through this method, so the invariant
// cannot regress. Collapsing never scrolls. A manual toggle drops the
// search's record of the node's earlier state, so the user's explicit
// choice survives a later un-match. The caller holds t.mu. See
// TheoryOfTreeTab and TheoryOfTreeSearch.
func (t *TUI) toggleTreeNodeByName(name string) {
	if t.treeTab.expanded == nil {
		t.treeTab.expanded = make(map[string]bool)
	}
	delete(t.treeTab.searchExpanded, name)
	wasExpanded := t.treeTab.expanded[name]
	t.treeTab.expanded[name] = !wasExpanded
	if !wasExpanded {
		t.scrollToTreeNode(name)
	}
}

// toggleTreeNodeSubtree flips one node's subtree fold, lazily creating the
// map because a press can arrive before any fold was recorded. A folded
// node hides its children and all their descendants; unfolding restores
// them with their own subtree folds and content expansions intact,
// because both states are recorded per node name. The caller holds t.mu.
// See TheoryOfTreeSubtreeFold.
func (t *TUI) toggleTreeNodeSubtree(name string) {
	if t.treeTab.subtreeCollapsed == nil {
		t.treeTab.subtreeCollapsed = make(map[string]bool)
	}
	t.treeTab.subtreeCollapsed[name] = !t.treeTab.subtreeCollapsed[name]
}

// toggleLastTreeExpandable expands or collapses the last expandable
// node of the session tree in depth-first order — typically the latest
// handoff or completion summary — so Enter works on the most recent
// collapsed body without a cursor. The flip routes through
// toggleTreeNodeByName, so expanding scrolls the view to the node's
// first display row. The stream projection carries no expansion, so
// Enter is inert there. See TheoryOfTreeTab.
func (t *TUI) toggleLastTreeExpandable() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.treeView == nil || t.treeTab.mode == treeViewStream {
		return
	}
	var last string
	var walk func(n *tree.Node)
	walk = func(n *tree.Node) {
		if treeNodeExpandable(n) {
			last = n.Name
		}
		for _, c := range n.Children() {
			walk(c)
		}
	}
	for _, c := range t.treeView.Root().Children() {
		walk(c)
	}
	if last != "" {
		t.toggleTreeNodeByName(last)
	}
}

// collapseAllTreeNodes folds or restores the Tree pane's nodes — the
// c key's action while the Tree tab holds the focus. The caller does not
// hold t.mu. See TheoryOfTreeTab.
func (t *TUI) collapseAllTreeNodes() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.treeView == nil || t.treeTab.mode == treeViewStream {
		return
	}
	expanded := make(map[string]bool)
	allCollapsed := true
	var walk func(n *tree.Node)
	walk = func(n *tree.Node) {
		// The expansion map is the authority, not the multi-line
		// predicate: a node whose one-line header truncates at the
		// pane width is expandable in the display too, and a manual
		// expand of it must break the all-collapsed state like any
		// other expand.
		if t.treeTab.expanded[n.Name] {
			expanded[n.Name] = true
			allCollapsed = false
		}
		for _, c := range n.Children() {
			walk(c)
		}
	}
	for _, c := range t.treeView.Root().Children() {
		walk(c)
	}
	if allCollapsed && t.treeTab.collapseAllSaved != nil {
		// Restore the nodes the last fold had expanded. The snapshot
		// carries only expanded entries, so nodes that arrived after
		// it keep the default collapsed form.
		t.treeTab.expanded = make(map[string]bool)
		for name := range t.treeTab.collapseAllSaved {
			t.treeTab.expanded[name] = true
		}
		// The restored map is the structure the user asked for; the
		// search's record of earlier states refers to the map the
		// fold replaced, so it clears with it. See
		// TheoryOfTreeSearch.
		t.treeTab.searchExpanded = nil
		return
	}
	// Fold branch: snapshot the currently expanded nodes, fold
	// everything, and anchor the view on the node the pane's top row
	// belonged to before the fold, so the items the user was reading
	// stay in view instead of the list jumping to the top. The rows
	// and the offset both come from the last render, so they agree;
	// when no node covers that row — the display never rendered —
	// the offset is left alone and the render's clamp bounds it.
	t.treeTab.collapseAllSaved = expanded
	if len(expanded) > 0 {
		anchorName := ""
		topRow := 0
		if sc := t.paneScrollLocked(t.tabIndex(tabTree)); sc != nil {
			topRow = sc.Offset
		}
		for _, r := range t.treeTab.rows {
			if topRow >= r.startRow && topRow < r.endRow {
				anchorName = r.name
				break
			}
		}
		t.treeTab.expanded = make(map[string]bool)
		// The fold replaced the map the search recorded its earlier
		// states against, so the record clears with it. See
		// TheoryOfTreeSearch.
		t.treeTab.searchExpanded = nil
		if anchorName != "" {
			t.scrollToTreeNode(anchorName)
		}
	}
}

func (t *TUI) treeDisplayLine(row int, box taiui.Box) (taiui.Line, bool) {
	idx := t.tabIndex(tabTree)
	base := panelStyle.BaseBG
	if t.tabs.Focus == idx {
		base = panelStyle.FocusBG
	}
	display := t.treeDisplay(treeContentWidth(box.Width()), base)
	if row < 0 || row >= len(display) {
		return taiui.Line{}, false
	}
	return display[row], true
}

func (t *TUI) treeFoldHoverElement(box taiui.Box, display []taiui.Line) taiui.Element {
	if t.treeView == nil || !t.ctlHover || !t.mouseReporting {
		return nil
	}
	if box.Width() <= 0 || box.Height() <= 0 || len(display) == 0 {
		return nil
	}
	idx := t.tabIndex(tabTree)
	// The pane's leftmost cells carry the subtree control column, whose
	// glyph the render path paints; the content fold column sits inside
	// the header text. See TheoryOfTreeSubtreeFold.
	if t.ctlHoverX >= box.Left && t.ctlHoverX < box.Left+controlColumnWidth {
		return t.treeSubtreeHoverElement(box, display)
	}
	options := taiui.DisplayWidthOptions()
	foldWidth := treeFoldSlotWidth(options)
	foldLeft := box.Left + t.treeTab.align.foldX
	if t.ctlHoverX < foldLeft || t.ctlHoverX >= foldLeft+foldWidth {
		return nil
	}
	if t.ctlHoverY <= box.Top || t.ctlHoverY >= box.Bottom {
		return nil
	}
	offset := 0
	if sc := t.paneScrollLocked(idx); sc != nil {
		offset = taiui.ClampOffset(sc.Offset, len(display), t.tuiPaneHeight(idx, box))
	}
	paneHeight := t.tuiPaneHeight(idx, box)
	row := offset + (t.ctlHoverY - box.Top - 1)
	for _, r := range t.treeTab.rows {
		if !r.expandable {
			continue
		}
		controlRow, visible := treeControlRow(r, offset, paneHeight)
		if !visible || controlRow != row {
			continue
		}
		return taiui.Text(treeFoldGlyph(t.treeTab.expanded[r.name]), taiui.Box{
			Top: t.ctlHoverY, Left: foldLeft, Bottom: t.ctlHoverY + 1, Right: foldLeft + foldWidth,
		}, taiui.Reverse(true))
	}
	return nil
}

// treeSubtreeHoverElement reports the subtree control column's affordance:
// the glyph of the node whose control lies under the pointer, rendered
// reversed so the press target is visible before any press. It mirrors
// treeFoldHoverElement for the leftmost column. See
// TheoryOfTreeSubtreeFold.
func (t *TUI) treeSubtreeHoverElement(box taiui.Box, display []taiui.Line) taiui.Element {
	if t.ctlHoverY <= box.Top || t.ctlHoverY >= box.Bottom {
		return nil
	}
	idx := t.tabIndex(tabTree)
	offset := 0
	if sc := t.paneScrollLocked(idx); sc != nil {
		offset = taiui.ClampOffset(sc.Offset, len(display), t.tuiPaneHeight(idx, box))
	}
	paneHeight := t.tuiPaneHeight(idx, box)
	row := offset + (t.ctlHoverY - box.Top - 1)
	for _, r := range t.treeTab.rows {
		if !r.subtree {
			continue
		}
		controlRow, visible := treeControlRow(r, offset, paneHeight)
		if !visible || controlRow != row {
			continue
		}
		return taiui.Text(treeSubtreeGlyph(t.treeTab.subtreeCollapsed[r.name]), taiui.Box{
			Top: t.ctlHoverY, Left: box.Left, Bottom: t.ctlHoverY + 1, Right: box.Left + controlColumnWidth,
		}, taiui.Reverse(true))
	}
	return nil
}

// treeFoldGlyph returns the fold column's glyph of a node: ▾ while
// expanded, ▸ while collapsed. See TheoryOfTreeTab.
func treeFoldGlyph(expanded bool) string {
	if expanded {
		return sectionGlyphExpanded
	}
	return sectionGlyphCollapsed
}

// treeSubtreeGlyph returns the subtree control column's glyph of a node:
// ▾ while the node's children show, ▸ while its whole subtree is hidden.
// See TheoryOfTreeSubtreeFold.
func treeSubtreeGlyph(collapsed bool) string {
	return treeFoldGlyph(!collapsed)
}

func (t *TUI) floatTreeControls(box taiui.Box, display []taiui.Line) {
	idx := t.tabIndex(tabTree)
	if idx < 0 || idx >= len(t.tabs.Expanded) || !t.tabs.Expanded[idx] || t.treeView == nil {
		return
	}
	// The pane's display and scroll bound come from the box its panel
	// renders in, which a searching pane insets below its search row;
	// the same box drives the fold column's geometry. See
	// TheoryOfTreeSearch.
	box = t.tabRenderBox(idx, box)
	if box.Width() <= 0 || box.Height() <= 0 || len(display) == 0 {
		return
	}
	offset := 0
	if sc := t.paneScrollLocked(idx); sc != nil {
		offset = taiui.ClampOffset(sc.Offset, len(display), t.tuiPaneHeight(idx, box))
	}
	paneHeight := t.tuiPaneHeight(idx, box)
	options := taiui.DisplayWidthOptions()
	foldWidth := treeFoldSlotWidth(options)
	foldX := t.treeTab.align.foldX
	for _, r := range t.treeTab.rows {
		if !r.expandable {
			continue
		}
		controlRow, visible := treeControlRow(r, offset, paneHeight)
		// The header row carries the glyph in its own text; only a
		// node whose header scrolled above the viewport needs the
		// floating control.
		if !visible || controlRow == r.startRow {
			continue
		}
		glyph := treeFoldGlyph(t.treeTab.expanded[r.name])
		if line, ok := treeFloatGlyph(display[controlRow], foldX, foldWidth, glyph, options); ok {
			display[controlRow] = line
		}
	}
	// The subtree control column: every node with children paints its
	// subtree glyph on the node's control row — the header row, or the
	// node's first visible row when the header scrolled above the
	// viewport. The header text carries blank cells there, so the
	// replacement never overwrites content. See
	// TheoryOfTreeSubtreeFold.
	for _, r := range t.treeTab.rows {
		if !r.subtree {
			continue
		}
		controlRow, visible := treeControlRow(r, offset, paneHeight)
		if !visible {
			continue
		}
		glyph := treeSubtreeGlyph(t.treeTab.subtreeCollapsed[r.name])
		if line, ok := treeFloatGlyph(display[controlRow], 0, controlColumnWidth, glyph, options); ok {
			display[controlRow] = line
		}
	}
}

func (t *TUI) toggleTreeControlAtClick(x, y int) bool {
	idx := t.tabIndex(tabTree)
	if idx < 0 || idx >= len(t.tabs.Expanded) || !t.tabs.Expanded[idx] || t.treeView == nil {
		return false
	}
	outer := t.tabs.Boxes(t.width, t.height)[idx]
	// The rendered box is the inset one while the pane searches, so
	// the press row maps onto the rows the panel shows; the outer box
	// drives the display, which reads only the width and stays
	// unchanged by the inset. See TheoryOfTreeSearch.
	box := t.tabRenderBox(idx, outer)
	if box.Width() <= 0 || box.Height() <= 0 {
		return false
	}
	if y < box.Top+1 || y >= box.Bottom {
		return false
	}
	display := wrappedDisplay(t, idx, outer)
	if len(display) == 0 {
		return false
	}
	align := t.treeTab.align
	options := taiui.DisplayWidthOptions()
	foldWidth := treeFoldSlotWidth(options)
	foldLeft := box.Left + align.foldX
	// Two columns carry controls: the pane's leftmost cells carry the
	// subtree control, and the header's fold column carries the content
	// fold. A press outside both is not a control press. See
	// TheoryOfTreeSubtreeFold.
	inSubtreeColumn := x >= box.Left && x < box.Left+controlColumnWidth
	if !inSubtreeColumn && (x < foldLeft || x >= foldLeft+foldWidth) {
		return false
	}
	offset := 0
	if sc := t.paneScrollLocked(idx); sc != nil {
		offset = taiui.ClampOffset(sc.Offset, len(display), t.tuiPaneHeight(idx, box))
	}
	paneHeight := t.tuiPaneHeight(idx, box)
	row := offset + (y - box.Top - 1)
	if inSubtreeColumn {
		// A press on the pane's left cells toggles the node's whole
		// subtree, the control the column paints. The clamped-row
		// computation is shared with the render path, so what is drawn
		// is what is pressed. See TheoryOfTreeSubtreeFold.
		for _, r := range t.treeTab.rows {
			if !r.subtree {
				continue
			}
			controlRow, visible := treeControlRow(r, offset, paneHeight)
			if !visible || controlRow != row {
				continue
			}
			t.toggleTreeNodeSubtree(r.name)
			return true
		}
		return false
	}
	for _, r := range t.treeTab.rows {
		if !r.expandable {
			continue
		}
		// The press toggles the node whose fold control renders on the
		// pressed row. The same clamped-row computation drives the
		// render path, so what is drawn is what is pressed. See
		// TheoryOfTreeTab.
		controlRow, visible := treeControlRow(r, offset, paneHeight)
		if !visible || controlRow != row {
			continue
		}
		t.toggleTreeNodeByName(r.name)
		return true
	}
	return false
}

func (t *TUI) scrollToTreeNode(name string) {
	idx := t.tabIndex(tabTree)
	outer := t.tabs.Boxes(t.width, t.height)[idx]
	// The rendered box is the inset one while the pane searches; the
	// scroll bound follows the rendered pane, so the expansion opens
	// at the node's first visible row. See TheoryOfTreeSearch.
	box := t.tabRenderBox(idx, outer)
	if box.Width() <= 0 || box.Height() <= 0 {
		return
	}
	display := wrappedDisplay(t, idx, outer)
	if len(display) == 0 {
		return
	}
	sc := t.paneScrollLocked(idx)
	if sc == nil {
		// A TUI built without layout state carries nothing to scroll;
		// the pane still renders and the fold still records itself. See
		// TheoryOfTUI.
		return
	}
	for _, r := range t.treeTab.rows {
		if r.name != name {
			continue
		}
		sc.Offset = taiui.ClampOffset(r.startRow, len(display), t.tuiPaneHeight(idx, box))
		sc.Follow = false
		return
	}
}

// hscrollTree moves the Tree pane's horizontal view by delta steps,
// clamped to the widest content of the last display. Only the focused,
// expanded Tree tab scrolls; any other focus ignores the key. The
// caller does not hold t.mu. See TheoryOfTreeTab.
func (t *TUI) hscrollTree(delta int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	idx := t.tabIndex(tabTree)
	if idx < 0 || t.tabs.Focus != idx || idx >= len(t.tabs.Expanded) || !t.tabs.Expanded[idx] {
		return
	}
	next := t.treeTab.hOffset + delta*treeHScrollStep
	if next < 0 {
		next = 0
	}
	if next > t.treeTab.hMax {
		next = t.treeTab.hMax
	}
	t.treeTab.hOffset = next
}

// treeAtClick handles a left press in the Tree pane: a press on an
// attempt node's jump marker jumps the Output tab to that attempt's
// output section; a press on the node's right-aligned time column
// switches that column between the elapsed fragment and the node's
// concrete creation time; a double-click — two presses at the same cell
// within treeDoubleClickWindow — toggles the node's expansion, so a
// single press on the text is inert and reading never expands or folds a
// node by accident; the fold column is the single-press toggle path (see
// toggleTreeControlAtClick). Presses outside the pane's content area
// are no-ops. Called with t.mu held. See TheoryOfTreeTab and
// TheoryOfTUIOutputSections.
func (t *TUI) treeAtClick(x, y int) {
	idx := t.tabIndex(tabTree)
	if idx < 0 || idx >= len(t.tabs.Expanded) || !t.tabs.Expanded[idx] {
		return
	}
	// The pane's box is the inset one while it searches, so the press
	// maps onto the rows the last display recorded and the search row
	// itself stays outside the content area. See TheoryOfTreeSearch.
	box := t.tabRenderBox(idx, t.tabs.Boxes(t.width, t.height)[idx])
	if x < box.Left || x >= box.Right || y <= box.Top || y >= box.Bottom {
		return
	}
	// The pane's view offset comes from its scroll state; a TUI built
	// without layout state reads offset 0, so the press still maps onto
	// the rows the last display recorded. See TheoryOfTUI.
	offset := 0
	if sc := t.paneScrollLocked(idx); sc != nil {
		offset = sc.Offset
	}
	row := offset + (y - box.Top - 1)
	node := t.treeNodeAtRow(row)
	if node == nil {
		return
	}
	pressCol := x - box.Left
	// A press on the node's right-aligned time column switches that
	// column between the elapsed fragment and the node's concrete
	// creation time. The timer is a control of its own, so the check
	// comes before the jump marker and the double-click logic: a second
	// press on the timer toggles the column back instead of counting as
	// a double-click. See TheoryOfTreeTab.
	if t.treeTimerAtClick(node, row, pressCol, box) {
		return
	}
	// Only the attempt node's jump marker jumps: the press must land
	// on the marker's own columns in the header's first display row.
	// The display lines render at the box's left edge, so the press
	// column maps directly onto the line's display columns. See
	// TheoryOfTUIOutputSections and TheoryOfTreeTab.
	if node.Type == tree.TypeAttempt {
		if line, ok := t.treeDisplayLine(row, box); ok {
			start, end, hasMarker := markerColumnRange(line.Text, taiui.DisplayWidthOptions())
			if hasMarker && pressCol >= start && pressCol < end {
				t.showOutputSection(t.sectionOfTreeNode(node))
				return
			}
		}
	}
	// A double-click — two presses at the same cell within
	// treeDoubleClickWindow — toggles the node; a single press on the
	// text is inert and only records the pair, so a reading press never
	// expands or folds a node by accident. The pair resets after a
	// toggle, and a press at a different cell or after the window
	// starts a new pair. The fold column is the single-press toggle
	// path. See TheoryOfTreeTab.
	now := time.Now()
	if now.Sub(t.lastTreePress) <= treeDoubleClickWindow &&
		x == t.lastTreePressX && y == t.lastTreePressY {
		t.lastTreePress = time.Time{}
		t.toggleTreeNodeAtRow(row)
		return
	}
	t.lastTreePress = now
	t.lastTreePressX = x
	t.lastTreePressY = y
}

// treeTimerAtClick switches one node's time column between the elapsed
// fragment and the node's concrete creation time when a left press lands
// on the timer's own cells of the node's header row, and reports whether
// it consumed the press. The timer right-aligns on the header, so the
// press must be on that row — a body row carries no timer — and inside
// the timer's cell range of the rendered line, measured with the same
// width options the renderer uses, so what is drawn is what is pressed.
// A press anywhere else on the row keeps the text's inert single-press
// contract, and the toggle is per node and per pane. See
// TheoryOfTreeTab.
func (t *TUI) treeTimerAtClick(node *tree.Node, row, pressCol int, box taiui.Box) bool {
	header := -1
	for _, r := range t.treeTab.rows {
		if r.name == node.Name {
			header = r.startRow
			break
		}
	}
	if header < 0 || row != header {
		return false
	}
	line, ok := t.treeDisplayLine(row, box)
	if !ok {
		return false
	}
	options := taiui.DisplayWidthOptions()
	elapsed := time.Duration(0)
	if node.InsertTime.After(t.startTime) {
		elapsed = node.InsertTime.Sub(t.startTime)
	}
	timerText := t.treeTimerText(node, elapsed)
	if !strings.HasSuffix(line.Text, timerText) {
		return false
	}
	lineWidth := options.String(line.Text)
	timerWidth := options.String(timerText)
	if pressCol < lineWidth-timerWidth || pressCol >= lineWidth {
		return false
	}
	if t.treeTab.timerAbsolute == nil {
		t.treeTab.timerAbsolute = make(map[string]bool)
	}
	t.treeTab.timerAbsolute[node.Name] = !t.treeTab.timerAbsolute[node.Name]
	return true
}

// sectionOfTreeNode resolves the output section an attempt node maps
// to: the section owned by the node's attempt number. -1 when the
// attempt produced no section. See TheoryOfTreeTab and
// TheoryOfTUIOutputSections.
func (t *TUI) sectionOfTreeNode(node *tree.Node) int {
	num, ok := attemptNumberOf(node.Content)
	if !ok {
		return -1
	}
	return t.eventSections[outputSectionOwner{attempt: num}]
}

func (t *TUI) treeTitleStatus() string {
	if t.treeView == nil {
		return ""
	}
	offset := t.scrolls[t.tabIndex(tabTree)].Offset
	for _, r := range t.treeTab.rows {
		if offset >= r.startRow && offset < r.endRow {
			n, ok := t.treeView.Node(r.name)
			if !ok {
				return ""
			}
			return treeTitleStatusOf(t.treeView, n)
		}
	}
	return ""
}

// treeTitleStatusOf walks n's ancestors for its run, loop, and attempt: a
// run node's number comes from its run-N name, a loop node's from its
// loop-N name, an attempt node's from its "attempt N" content. Available
// parts join with " / "; none renders "". See TheoryOfTabTitleStatus and
// pipeline.TheoryOfGoalRuns.
func treeTitleStatusOf(tr *tree.Tree, n *tree.Node) string {
	run, loop, attempt := 0, 0, 0
	cur := n
	for {
		switch cur.Type {
		case tree.TypeRun:
			if run == 0 {
				if num, ok := treeRunNumberOf(cur); ok {
					run = num
				}
			}
		case tree.TypeLoop:
			if loop == 0 {
				if num, ok := treeLoopNumberOf(cur); ok {
					loop = num
				}
			}
		case tree.TypeAttempt:
			if attempt == 0 {
				if num, ok := attemptNumberOf(cur.Content); ok {
					attempt = num
				}
			}
		}
		if (run != 0 && loop != 0 && attempt != 0) || cur.Parent == "" {
			break
		}
		parent, ok := tr.Node(cur.Parent)
		if !ok {
			break
		}
		cur = parent
	}
	var segments []string
	if run != 0 {
		segments = append(segments, fmt.Sprintf("run %d", run))
	}
	if loop != 0 {
		segments = append(segments, fmt.Sprintf("loop %d", loop))
	}
	if attempt != 0 {
		segments = append(segments, fmt.Sprintf("attempt %d", attempt))
	}
	return statusText(segments...)
}

// treeLoopNumberOf parses the loop number from a loop node's loop-N
// name. See TheoryOfTreeTitleStatus.
func treeLoopNumberOf(n *tree.Node) (int, bool) {
	var num int
	if _, err := fmt.Sscanf(n.Name, "loop-%d", &num); err == nil {
		return num, true
	}
	return 0, false
}

// treeRunNumberOf parses the run number from a run node's run-N name. See
// TheoryOfTabTitleStatus and pipeline.TheoryOfGoalRuns.
func treeRunNumberOf(n *tree.Node) (int, bool) {
	var num int
	if _, err := fmt.Sscanf(n.Name, "run-%d", &num); err == nil {
		return num, true
	}
	return 0, false
}

// titleStatusElement renders a tab title's left status over the title
// row: it starts two cells after the box's left edge and ends where the
// centered fixed name begins, so the mutable state never paints over the
// name. It returns nil when the row leaves no room between the two. See
// TheoryOfTabTitleStatus.
func titleStatusElement(box taiui.Box, label string, status string, focused bool) taiui.Element {
	left := box.Left + 2
	right := titleLabelStart(box, label)
	if right <= left {
		// The row cannot hold both the status and the fixed name: the
		// name wins, because the tab's identity is what the reader
		// navigates by. See TheoryOfTabTitleStatus.
		return nil
	}
	base := panelStyle.BaseBG
	fg := panelStyle.LabelFG
	if focused {
		base = panelStyle.FocusBG
		fg = panelStyle.FocusLabelFG
	}
	// Text's variadic list sits at the first parameter, so the status
	// string joins the slice as its first element and the list spreads
	// once; a mixed form (leading string plus a spread) does not
	// compile.
	specs := []any{
		status,
		taiui.Box{Top: box.Top, Left: left, Bottom: box.Top + 1, Right: right},
		taiui.FGColor(fg),
	}
	if base != taiui.NoColor {
		specs = append(specs, taiui.BGColor(base))
	}
	if focused {
		specs = append(specs, taiui.Bold(true))
	}
	return taiui.Text(specs...)
}
