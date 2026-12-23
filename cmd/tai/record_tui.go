package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/clipperhouse/displaywidth"
	"github.com/gdamore/tcell/v3/color"
	"github.com/gdamore/tcell/v3/tty"
	"github.com/reusee/dscope"
	"github.com/reusee/tai/apps"
	"github.com/reusee/tai/records"
	"github.com/reusee/tai/taiui"
	"github.com/reusee/tai/tree"
)

const TheoryOfRecordBrowser = `
Record browser theory (cmd/tai):
- The record subcommand's TUI is a dedicated browser, not the generation
  TUI: one tab — the record tab — with no generation state, no output
  pane, and no chat input. It owns its own terminal session
  (taiui.Session) and renders three views of that one tab: the record
  list, the tree of an opened record, and a search's match list.
- The RecordBrowserEnabled marker states that the selected command's
  TUI is the browser. The record command provides it for its browsing
  modes — the list and an opened record — and withdraws it in the
  analysis mode, which streams model output and runs a generation the
  browser does not render, so an analysis keeps the generation TUI.
- The list view shows every recorded session, most recent first, one
  line per record, read through records.ListSessionInfos; the -session
  flag opens its record directly on entry. The selected record is the
  browser's one focus: the up and down keys, the page keys, home and
  end, and the wheel move it, and Enter or a double click opens it.
- Each row ends with the chat preview of the record's user inputs, so a
  record is picked by what was asked. The metadata before it stays
  compact — id, command, start date, status, operation count — so the
  preview keeps most of the row width; the full timestamp remains in
  the transcript. See records.TheoryOfSessionBrowsing.
- The "/" key opens a one-row keyword bar over the browser, and Enter
  searches within the scope of the view that opened it. The record list
  searches EVERY recorded session through records.SearchRecordNodes,
  because the user remembers a phrase and not the session that wrote
  it; an opened record searches its own tree through
  records.SearchRecordTree, because a reader inside one record asks
  about that record. Those two rules are
  records.TheoryOfGlobalRecordSearch's and
  records.TheoryOfRecordLocalSearch's subject. The bar takes the
  keyboard while it is open: a plain character edits the keyword
  instead of running a navigation action, Enter runs the search, and
  Esc or Ctrl-C closes the bar. The terminal cursor shows at the
  editing position exactly while the bar is open.
- The match list is the third view: one row per matched node, carrying
  the session, the node's type, author, and name, and the matched line
  as the preview. A local search fills the same list above its record,
  so the session column repeats the one record the rows belong to. The
  up and down keys, the page keys, home and end, and the wheel move its
  selection; Enter or a double click opens the match's record — loading
  it when it is not the current one — and jumps the tree to the matched
  node.
- A jump opens the record's structure: the whole projection (the v-key
  filters would hide a node the user asked for), every subtree fold on
  the node's path cleared, the node expanded when the keyword was found
  in its content, and the view scrolled so the node's first row lands at
  the pane top. The tree's own expansion invariant supplies the last
  step (see TheoryOfTreeTab).
- Esc steps back one level along the same path: the tree closes to the
  match list it was opened from, or to the record list when no match
  list opened it, and a match list closes to the view its search ran
  from — the record list for a global search, the record's tree for a
  local one. A press on the title row's status follows the same path.
- The tree view renders the opened record's tree with the Tree tab's own
  rendering and pointer interaction — the same rows, fold column,
  previews, expansions, and collapse-all — so a record is browsed
  exactly like a live session, except that the tree carries no keyboard
  focus: the up, down, left, right, page, home, and end keys and the
  wheel scroll its content, matching the generation TUI's pane
  scrolling, and Enter is inert there. The tree is reconstructed from
  the recorded operation stream with tree.Replay
  (records.LoadSessionTree); the pane is one TUI value whose tab layout
  holds exactly one tab, so the shared paths read the pane's box, scroll
  state, and row ranges from it and what is drawn is what is pressed.
  The elapsed timer counts from the record's start, so a row shows how
  far into the session its node was written.
- The tree view also carries the swipe: a press inside the tree's
  content area anchors a drag-scroll, a button-held drag scrolls the
  record from the press origin, and the release ends it, so a swipe the
  terminal reports as a drag moves the tree the way the wheel does. The
  list view carries no drag — its selection moves by the wheel and the
  scroll keys — and the browser's single tab is always expanded and
  focused, so a press never reaches the label-strip toggle and the title
  row stays the navigation's own.
- The scroll keys refresh the pane's display and scroll bounds before
  scrolling, so a key press never depends on a render having happened
  since the last change; the row ranges the pointer mapping reads come
  from the same display.
- The title row's left side carries the status: "count N" for the record
  list, "matches N" while a match list is the view or waits below the
  record it opened, and "id N" while a record is open. A press on the
  status steps back one level; the two leading cells stay untouched,
  keeping the title row's rule at the box edge. The title's center
  carries only the fixed tab name "Record". See TheoryOfTabTitleStatus.
- Rendering stays a plain function of the browser's state: the browser
  rebuilds a full element tree per frame from its records, the opened
  tree, and the projection, following the TUI's rendering pattern.
`

const TheoryOfRecordOpenFailure = `
A listed record always opens. A corrupt stream still renders: the
reconstruction carries every operation that applied, and the skipped ones
render as the reason at the screen's bottom row, because a viewer that
refused the record would hide the session the user asked to read. Only a
legacy row without operations has no tree, and it opens to the pane that
states the record has no nodes with its reason at the bottom row, because
a press that changes nothing reads as a broken key and hides the reason.
Stepping back with Esc returns to the list, so a broken record never traps
the browser.
`

// The record browser's fixed labels. See TheoryOfRecordBrowser.
const (
	// recordTabTitle names the browser's single tab.
	recordTabTitle = "Record"

	// recordNavIndent keeps the title row's two leading cells untouched,
	// so the title's own rule stays visible at the box edge.
	recordNavIndent = 2
)

var recordBrowserHelp = []string{
	"up / down\tmove the record or match selection; scroll the tree",
	"left / right\tscroll the opened record's tree horizontally",
	"enter\topen the selected record or match; run the keyword search",
	"page up / down\ta page of records or matches; a page of tree rows",
	"home / end\tfirst / last record, match, or row",
	"esc\tclose the keyword bar; step back one view level",
	"/\tsearch for a keyword: every record from the list, the opened record alone",
	"click\tselect a record or match",
	"double-click\topen a record or match; toggle a tree node's expansion",
	"tree column\tclick ▸ / ▾ to collapse / expand the node",
	"subtree column\tclick ▸ / ▾ at a node's left to hide / show its whole subtree",
	"c\tfold every node of the tree; press again to restore",
	"v\tcycle the tree's projection (all / summary / model / stream)",
	"wheel\tscroll the tree; move the record or match selection",
	"r\treload the record list",
	"title status\tclick the count / matches / id segments to step back one level",
	"q / Ctrl-C\tquit (press again to confirm); Esc closes the keyword bar",
	"?\ttoggle this help overlay",
}

// RecordBrowserEnabled marks an app whose TUI is the dedicated record
// browser instead of the generation TUI. See TheoryOfRecordBrowser.
type RecordBrowserEnabled bool

func (Module) RecordBrowserEnabled() RecordBrowserEnabled {
	return false
}

func runRecordBrowser(scope dscope.Scope) {
	// The display colors come from the resolved tui config section, like
	// the generation TUI. See TheoryOfUIStyle.
	scope.Get[UIStyle]().apply()
	browser, err := newRecordBrowser(
		scope.Get[records.ListSessionInfos](),
		scope.Get[records.LoadSessionTree](),
		scope.Get[records.SearchRecordNodes](),
		int64(scope.Get[records.SessionID]()),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot start TUI: %v; continuing without TUI\n", err)
		scope.Get[apps.App]().Call(scope)
		return
	}
	if err := browser.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

type RecordBrowser struct {
	tty      tty.Tty
	screen   *taiui.TerminalScreen
	updateCh chan struct{}
	width    int
	height   int
	// tabs is the browser's one-tab layout: the record tab is always
	// expanded and focused, and the shared tree paths read the pane's
	// box from it.
	tabs *taiui.Tabs

	listSessions records.ListSessionInfos
	loadTree     records.LoadSessionTree
	// searchNodes searches every recorded session's tree by keyword; it
	// backs the global search the "/" key runs from the record list. See
	// records.TheoryOfGlobalRecordSearch.
	searchNodes records.SearchRecordNodes
	// openSession is the record the -session flag selects: the browser
	// opens it before the list is browsed. Zero means the list view.
	openSession int64

	infos    []records.SessionInfo
	selected int

	// The search's state. searching reports that the keyword bar holds
	// the keyboard; searchBar carries the typed keyword and the editing
	// cursor; searchKeyword is the keyword the match list on screen
	// answers; matches is that list; showingMatches reports that the
	// match list is the view; matchesRecord is the record that list
	// answers, zero for the global search the record list runs;
	// matchReturn reports that an opened record sits above a match list;
	// and matchSelected is the list's selection. searchCursorShown tracks
	// the terminal cursor across renders, so the cursor shows at the
	// editing position exactly while the bar is open. See
	// TheoryOfRecordBrowser, records.TheoryOfGlobalRecordSearch, and
	// records.TheoryOfRecordLocalSearch.
	searching         bool
	searchBar         taiui.InputBar
	searchKeyword     string
	matches           []records.RecordSearchMatch
	showingMatches    bool
	matchesRecord     int64
	matchReturn       bool
	matchSelected     int
	searchCursorShown bool

	// currentID is the opened record's id; 0 means the list view.
	currentID int64
	// treePane carries the opened record's tree and the Tree tab's
	// rendering and interaction state. See TheoryOfRecordBrowser.
	treePane *TUI

	// listPressPair and matchPress record the previous left press at one
	// cell of the record list and of the match list, so a second press at
	// the same cell within the double-click window opens the entry under
	// it. See recordPressPair.hit.
	listPressPair recordPressPair
	matchPress    recordPressPair

	err      string
	quit     taiui.QuitConfirm
	showHelp bool

	mouseReporting bool
}

// newRecordTreePane builds the tree pane of one record: a TUI value whose
// tab layout holds exactly one tab, so the shared tree rendering and
// press paths read the pane's box, scroll state, and row ranges from it.
// See TheoryOfRecordBrowser.
func newRecordTreePane(tabs *taiui.Tabs, width, height int) *TUI {
	return &TUI{
		tabs:     tabs,
		scrolls:  []taiui.ScrollState{{}},
		updateCh: make(chan struct{}, 1),
		width:    width,
		height:   height,
	}
}

func newRecordBrowser(
	listSessions records.ListSessionInfos,
	loadTree records.LoadSessionTree,
	searchNodes records.SearchRecordNodes,
	openSession int64,
) (*RecordBrowser, error) {
	term, err := taiui.OpenTty()
	if err != nil {
		return nil, err
	}
	width, height := 80, 25
	if ws, err := term.WindowSize(); err == nil && ws.Width > 0 && ws.Height > 0 {
		width, height = ws.Width, ws.Height
	}
	tabs := taiui.NewTabs(1)
	// The single tab is always expanded and focused: the record view is
	// the whole browser, so no tab-machine navigation applies.
	tabs.FocusTab(0)
	return &RecordBrowser{
		tty:            term,
		screen:         taiui.NewTerminalScreen(term, width, height),
		updateCh:       make(chan struct{}, 1),
		width:          width,
		height:         height,
		tabs:           tabs,
		listSessions:   listSessions,
		loadTree:       loadTree,
		searchNodes:    searchNodes,
		openSession:    openSession,
		treePane:       newRecordTreePane(tabs, width, height),
		mouseReporting: true,
	}, nil
}

// Run drives the browser's terminal session until the user quits. The
// session owns the raw-mode lifecycle, mouse reporting, key decoding,
// and resize notification, and the browser supplies its two views and
// its key dispatch. See taiui.TheoryOfSession.
func (b *RecordBrowser) Run() error {
	b.loadList()
	if b.openSession != 0 {
		b.openRecord(b.openSession)
	}
	return (&taiui.Session{
		Tty:    b.tty,
		Screen: b.screen,
		Update: b.updateCh,
		Mouse:  true,
		Render: b.render,
		Key:    b.handleKey,
		OnResize: func(width, height int) {
			b.width, b.height = width, height
		},
	}).Run()
}

// loadList reads the recorded sessions into the browser's list state. An
// unavailable database is reported in the pane instead of aborting the
// browser. See TheoryOfRecordBrowser.
func (b *RecordBrowser) loadList() {
	infos, err := b.listSessions()
	if err != nil {
		b.err = err.Error()
		return
	}
	b.err = ""
	b.infos = infos
	b.selectRecord(b.selected)
}

// selectRecord moves the list selection to idx, clamped to the list.
func (b *RecordBrowser) selectRecord(idx int) {
	if len(b.infos) == 0 {
		b.selected = 0
		return
	}
	b.selected = min(max(idx, 0), len(b.infos)-1)
}

// openRecord loads the record's tree and switches the browser to the
// tree view. A record whose stream cannot be replayed still opens: the
// pane states that the record has no nodes and the failure renders at
// the screen's bottom row, so a listed record always answers a press
// where the user looked. See TheoryOfRecordOpenFailure.
func (b *RecordBrowser) openRecord(id int64) {
	tr, err := b.loadTree(id)
	p := b.treePane
	paneIdx := p.treeTab.paneIdx
	p.mu.Lock()
	// A fresh pane state per record: the expansion, projection, row
	// ranges, and wrap cache all belong to the opened record's tree.
	p.treeView = tr
	p.treeTab = treeTabState{paneIdx: paneIdx}
	p.treeTab.expanded = make(map[string]bool)
	p.treeTab.seen = make(map[string]bool)
	if tr != nil {
		p.seedTreeExpansions(tr.Root())
		p.startTime = recordStartTime(b.infos, id, tr)
	} else {
		// The elapsed timer needs an anchor even without a tree; the
		// zero time would make every row report a half-century.
		p.startTime = time.Now()
	}
	p.scrolls[paneIdx] = taiui.ScrollState{}
	p.mu.Unlock()
	b.currentID = id
	// A freshly opened record is the view: a match list or a jump that
	// led here is spent. See TheoryOfRecordBrowser.
	b.showingMatches = false
	b.matchReturn = false
	b.err = ""
	if err != nil {
		b.err = err.Error()
	}
}

// backToList returns to the record list from an opened record.
func (b *RecordBrowser) backToList() {
	if b.currentID == 0 {
		return
	}
	p := b.treePane
	paneIdx := p.treeTab.paneIdx
	p.mu.Lock()
	p.treeView = nil
	p.treeTab = treeTabState{paneIdx: paneIdx}
	p.mu.Unlock()
	b.currentID = 0
	b.err = ""
}

// recordStartTime returns the anchor of the tree's elapsed timer: the
// record's recorded start time when it parses, otherwise the earliest
// node time of the replayed tree. See TheoryOfRecordBrowser.
func recordStartTime(infos []records.SessionInfo, id int64, tr *tree.Tree) time.Time {
	for _, info := range infos {
		if info.ID != id {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, info.StartTime); err == nil {
			return t
		}
		break
	}
	var start time.Time
	for _, n := range tr.Filter(func(*tree.Node) bool { return true }) {
		if n.InsertTime.IsZero() {
			continue
		}
		if start.IsZero() || n.InsertTime.Before(start) {
			start = n.InsertTime
		}
	}
	if start.IsZero() {
		// The timer must never count from the zero time: every node
		// would report a half-century of elapsed time.
		return time.Now()
	}
	return start
}

func (b *RecordBrowser) render() {
	width := max(b.width, 1)
	height := max(b.height, 1)
	box := b.tabBox()
	b.syncTreePane()
	// The match list wins over the tree: a search run inside an opened
	// record shows its matches above that record. See
	// TheoryOfRecordBrowser.
	var view taiui.Element
	switch {
	case b.showingMatches:
		view = b.matchesView(box)
	case b.currentID != 0:
		view = b.treeView(box)
	default:
		view = b.listView(box)
	}
	elements := []any{view}
	// The status bar is skipped when the title row cannot hold both it
	// and the centered fixed name. See TheoryOfTabTitleStatus.
	if el := b.navElement(box); el != nil {
		elements = append(elements, el)
	}
	if b.err != "" {
		elements = append(elements, b.errorElement(width, height))
	}
	// The keyword bar occupies the screen's bottom row while it is open,
	// drawn over the error row it may share. See TheoryOfRecordBrowser.
	if b.searching {
		elements = append(elements, b.searchElement(width, height))
	}
	root := taiui.Overlay(elements...)
	if b.showHelp {
		root = taiui.Overlay(root, taiui.HelpOverlay(recordBrowserHelp, 16, width, height))
	}
	if b.quit.Pending() {
		root = taiui.Overlay(root, taiui.QuitConfirmBar(width, height))
	}
	taiui.Render(root, b.screen)
	b.syncSearchCursor()
}

// syncTreePane carries the browser's terminal size and mouse state into
// the tree pane, which the shared press paths read.
func (b *RecordBrowser) syncTreePane() {
	p := b.treePane
	p.width = b.width
	p.height = b.height
	p.mouseReporting = b.mouseReporting
}

// tabBox is the single tab's box, which tiles the whole screen.
func (b *RecordBrowser) tabBox() taiui.Box {
	return b.tabs.Boxes(max(b.width, 1), max(b.height, 1))[0]
}

// listBox is the list's box: the tab's content area below the title row.
func (b *RecordBrowser) listBox() taiui.Box {
	box := b.tabBox()
	return taiui.Box{Top: box.Top + 1, Left: box.Left, Bottom: box.Bottom, Right: box.Right}
}

// treeScroll is the tree pane's scroll state.
func (b *RecordBrowser) treeScroll() *taiui.ScrollState {
	return &b.treePane.scrolls[b.treePane.tabIndex(tabTree)]
}

func (b *RecordBrowser) navText() string {
	segments := []string{fmt.Sprintf("count %d", len(b.infos))}
	// The matches stand while their list is the view and while the tree
	// it opened sits above them, so a jump keeps its way back on screen.
	// See TheoryOfRecordBrowser.
	if b.showingMatches || b.matchReturn {
		segments = append(segments, fmt.Sprintf("matches %d", len(b.matches)))
	}
	if b.currentID != 0 {
		segments = append(segments, fmt.Sprintf("id %d", b.currentID))
	}
	return statusText(segments...)
}

// navHit reports whether a press landed on the status bar: the drawn
// text's own cells on the title row, clipped where the centered fixed
// name begins, so the hit range matches what is drawn. See
// TheoryOfRecordBrowser and TheoryOfTabTitleStatus.
func (b *RecordBrowser) navHit(x, y int) bool {
	box := b.tabBox()
	left := box.Left + recordNavIndent
	if y != box.Top || x < left {
		return false
	}
	right := min(left+taiui.DisplayWidthOptions().String(b.navText()), titleLabelStart(box, recordTabTitle))
	return x < right
}

// navElement draws the status bar over the title row's left side; it
// starts two cells after the box's left edge and ends where the centered
// fixed name begins, so the status never paints over the name. It
// returns nil when the row leaves no room between the two. See
// TheoryOfRecordBrowser and TheoryOfTabTitleStatus.
func (b *RecordBrowser) navElement(box taiui.Box) taiui.Element {
	left := box.Left + recordNavIndent
	right := titleLabelStart(box, recordTabTitle)
	if right <= left {
		return nil
	}
	specs := []any{
		b.navText(),
		taiui.Box{Top: box.Top, Left: left, Bottom: box.Top + 1, Right: right},
		taiui.FGColor(panelStyle.FocusLabelFG),
		taiui.Bold(true),
	}
	if panelStyle.FocusBG != taiui.NoColor {
		specs = append(specs, taiui.BGColor(panelStyle.FocusBG))
	}
	return taiui.Text(specs...)
}

// errorElement shows the last reported error on the screen's bottom row,
// so a failed load is visible without leaving the browser.
func (b *RecordBrowser) errorElement(width, height int) taiui.Element {
	row := max(height-1, 0)
	return taiui.Text(b.err,
		taiui.Box{Top: row, Left: 0, Bottom: height, Right: width},
		taiui.FGColor(color.PaletteColor(9)),
	)
}

// listView renders the record list: the panel that carries the tab's
// title row plus a List, whose own window centers on the selection; the
// list's box is the panel's content area. The record count renders at the
// title row's left side, never in the center. See TheoryOfRecordBrowser
// and TheoryOfTabTitleStatus.
func (b *RecordBrowser) listView(box taiui.Box) taiui.Element {
	if len(b.infos) == 0 {
		return taiui.TabPanel(box, recordTabTitle, recordTabTitle, true, true, false,
			[]taiui.Line{{Text: "no recorded sessions"}}, taiui.ScrollState{}, panelStyle)
	}
	items := make([]string, 0, len(b.infos))
	for _, info := range b.infos {
		items = append(items, recordListItem(info))
	}
	panel := taiui.TabPanel(box, recordTabTitle, recordTabTitle, true, true, false, nil, taiui.ScrollState{}, panelStyle)
	list := taiui.List(items, b.selected,
		b.listBox(),
		taiui.ListStyle(taiui.SameStyle.SetReverse(true)),
	)
	return taiui.Overlay(panel, list)
}

// treeView renders the opened record's tree: the pane's shared tree
// display through the tab panel, with the fold column's hover affordance
// on top. The opened record's id renders at the title row's left side,
// never in the center. See TheoryOfRecordBrowser and
// TheoryOfTabTitleStatus.
func (b *RecordBrowser) treeView(box taiui.Box) taiui.Element {
	p := b.treePane
	if p.treeView == nil {
		return taiui.TabPanel(box, recordTabTitle, recordTabTitle, true, true, false,
			[]taiui.Line{{Text: "no nodes in the recorded tree"}}, taiui.ScrollState{}, panelStyle)
	}
	paneIdx := p.treeTab.paneIdx
	contentWidth := treeContentWidth(box.Width())
	p.mu.Lock()
	display := p.treeDisplay(contentWidth, panelStyle.FocusBG)
	p.scrolls[paneIdx].Update(len(display), taiui.PaneHeight(box))
	p.floatTreeControls(box, display)
	p.mu.Unlock()
	panel := taiui.TabPanel(box, recordTabTitle, recordTabTitle, true, true, false,
		display, p.scrolls[paneIdx], panelStyle)
	elements := []any{panel}
	if el := p.treeFoldHoverElement(box, display); el != nil {
		elements = append(elements, el)
	}
	return taiui.Overlay(elements...)
}

// syncTreeScroll recomputes the tree pane's display when a record is
// open and updates the pane's scroll bounds from it, so the row ranges
// the pointer mapping reads and the content extent the scroll keys clamp
// against are current. The pane caches its wrapped node lines, so the
// call is cheap; the shared press paths already recompute the display,
// and the scroll keys read the same extent, so they must not depend on a
// render having happened since the last change. The caller must not hold
// the pane's lock. See TheoryOfRecordBrowser.
func (b *RecordBrowser) syncTreeScroll() {
	p := b.treePane
	if p.treeView == nil {
		return
	}
	box := b.tabBox()
	p.mu.Lock()
	display := p.treeDisplay(treeContentWidth(box.Width()), panelStyle.FocusBG)
	p.scrolls[p.treeTab.paneIdx].Update(len(display), taiui.PaneHeight(box))
	p.mu.Unlock()
}

// recordListItem renders one list row: the record's id, command, compact
// start date, status, and operation count, followed by the chat preview of
// its user inputs. The date stays compact so the preview — the browsing key
// — keeps most of the row; the full timestamp remains in the transcript and
// the tree's elapsed timer. See TheoryOfRecordBrowser.
func recordListItem(info records.SessionInfo) string {
	status := info.Status
	if status == "" {
		status = "unknown"
	}
	row := fmt.Sprintf("#%-4d %-12s %-10s %-8s %6d ops  %s",
		info.ID, info.Command, recordStartText(info.StartTime), status, info.OpCount, info.Chat)
	return strings.TrimRight(row, " ")
}

// recordStartText renders a record's start time as its local calendar date:
// the list row keeps the date and leaves the width to the chat preview, and
// the full timestamp remains in the transcript. An unparseable value is
// truncated as is. See TheoryOfRecordBrowser.
func recordStartText(start string) string {
	if t, err := time.Parse(time.RFC3339Nano, start); err == nil {
		return t.Local().Format("2006-01-02")
	}
	return displaywidth.TruncateString(start, 10, "…")
}

func (b *RecordBrowser) move(delta int) {
	switch {
	case b.showingMatches:
		b.selectMatch(b.matchSelected + delta)
	case b.currentID != 0:
		b.syncTreeScroll()
		b.treeScroll().Scroll(delta)
	default:
		b.selectRecord(b.selected + delta)
	}
}

func (b *RecordBrowser) pageMove(direction int) {
	switch {
	case b.showingMatches:
		b.selectMatch(b.matchSelected + direction*max(b.listBox().Height(), 1))
	case b.currentID != 0:
		b.syncTreeScroll()
		b.treeScroll().PageScroll(direction, taiui.PaneHeight(b.tabBox()))
	default:
		b.selectRecord(b.selected + direction*max(b.listBox().Height(), 1))
	}
}

func (b *RecordBrowser) moveTo(last bool) {
	switch {
	case b.showingMatches:
		if last {
			b.selectMatch(len(b.matches) - 1)
		} else {
			b.selectMatch(0)
		}
	case b.currentID != 0:
		top := 0
		if last {
			// A large sentinel offset sticks the view to the tail,
			// matching the generation TUI's end key. See
			// taiui.ScrollState.ScrollTo.
			top = 1 << 30
		}
		b.syncTreeScroll()
		b.treeScroll().ScrollTo(top)
	default:
		if last {
			b.selectRecord(len(b.infos) - 1)
		} else {
			b.selectRecord(0)
		}
	}
}

func (b *RecordBrowser) openSelected() {
	if b.showingMatches {
		if len(b.matches) > 0 {
			b.openMatch(b.matches[b.matchSelected])
		}
		return
	}
	if b.currentID != 0 {
		return
	}
	if len(b.infos) == 0 {
		return
	}
	b.openRecord(b.infos[b.selected].ID)
}

func (b *RecordBrowser) listPress(x, y int) {
	idx, ok := listRowIndex(b.listBox(), len(b.infos), b.selected, x, y)
	if !ok {
		return
	}
	if b.listPressPair.hit(x, y, time.Now()) {
		b.openRecord(b.infos[idx].ID)
		return
	}
	b.selectRecord(idx)
}

// treePress handles a left press in the tree view: the fold column's
// control toggles the node under it — the Tree tab's own path — and any
// other text press runs the Tree tab's click handling, which toggles
// the node on a double-click and keeps a single press inert, so the
// record is browsed exactly like a live session. A press never moves a
// focus: the tree view carries none. See TheoryOfRecordBrowser.
func (b *RecordBrowser) treePress(x, y int) {
	p := b.treePane
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.toggleTreeControlAtClick(x, y) {
		return
	}
	p.treeAtClick(x, y)
}

func (b *RecordBrowser) handleMouseKey(key string) bool {
	event, x, y, ok := taiui.ParseMouseKey(key)
	if !ok {
		return false
	}
	if b.searching {
		// The keyword bar holds the keyboard while it is open, so a
		// pointer event never reaches the view beneath it; Esc closes
		// the bar. See TheoryOfRecordBrowser.
		return false
	}
	switch event {
	case "motion":
		// No-button motion drives the tree's fold-column hover, the
		// same affordance the Tree tab shows.
		b.treePane.ctlHover = true
		b.treePane.ctlHoverX = x
		b.treePane.ctlHoverY = y
	case "wheel-up":
		b.move(-1)
	case "wheel-down":
		b.move(1)
	case "leftdrag":
		// A swipe the terminal reports as a button-held drag scrolls the
		// record's tree from the press origin, so the content follows
		// the pointer. The list view and the match list carry no drag:
		// their selection moves by the wheel and the scroll keys. See
		// TheoryOfRecordBrowser.
		if b.currentID == 0 || b.showingMatches {
			break
		}
		b.syncTreeScroll()
		b.treePane.mouse.Drag(b.tabs, b.treePane.scrolls, y)
	case "release":
		b.treePane.mouse.Release()
	case "left":
		// Any press cancels a pending quit confirmation before its
		// normal processing, so an accidental quit press never loses
		// the session.
		b.quit.Cancel()
		if b.showHelp {
			box := taiui.HelpOverlayBox(recordBrowserHelp, b.width, b.height)
			if x >= box.Left && x < box.Right && y >= box.Top && y < box.Bottom {
				b.showHelp = false
			}
			return false
		}
		if b.navHit(x, y) {
			b.stepBack()
			return false
		}
		// The match list covers whatever it was opened from, so its
		// rows take the press first. See TheoryOfRecordBrowser.
		if b.showingMatches {
			b.matchesPress(x, y)
			break
		}
		if b.currentID == 0 {
			b.listPress(x, y)
			break
		}
		// A press inside the tree's content area anchors a swipe. The
		// browser's single tab is always expanded and focused, so the
		// press must not reach the label-strip toggle; the title row
		// stays the navigation's own. See TheoryOfRecordBrowser.
		box := b.tabBox()
		if y > box.Top && y < box.Bottom {
			b.treePane.mouse.Press(b.tabs, b.treePane.scrolls, b.width, b.height, x, y)
		}
		b.treePress(x, y)
	}
	return false
}

func (b *RecordBrowser) handleKey(key string) bool {
	if b.searching {
		return b.handleSearchKey(key)
	}
	if strings.HasPrefix(key, taiui.MouseKeyPrefix) {
		return b.handleMouseKey(key)
	}
	// Any key other than a quit key cancels a pending quit confirmation
	// before its normal processing, so an accidental quit press never
	// loses the session. See taiui.TheoryOfSessionChrome.
	if key != "q" && key != "Q" && key != "ctrl-c" {
		b.quit.Cancel()
	}
	switch key {
	case "q", "Q", "ctrl-c":
		return b.quit.QuitKeyPressed()
	case "/":
		if b.showHelp {
			break
		}
		b.openSearch()
	case "?":
		b.showHelp = !b.showHelp
	case "esc":
		if b.showHelp {
			b.showHelp = false
			break
		}
		b.stepBack()
	case "up":
		b.move(-1)
	case "down":
		b.move(1)
	case "left":
		// The left and right keys scroll the opened record's tree
		// horizontally through the same Tree tab window the live
		// session renders. The list and match views carry no
		// horizontal scroll. See TheoryOfRecordBrowser and
		// TheoryOfTreeTab.
		if b.currentID != 0 && !b.showingMatches {
			b.syncTreeScroll()
			b.treePane.hscrollTree(-1)
		}
	case "right":
		if b.currentID != 0 && !b.showingMatches {
			b.syncTreeScroll()
			b.treePane.hscrollTree(1)
		}
	case "pageup":
		b.pageMove(-1)
	case "pagedown":
		b.pageMove(1)
	case "home":
		b.moveTo(false)
	case "end":
		b.moveTo(true)
	case "enter":
		b.openSelected()
	case "v":
		// The projection keys act on the tree alone, never on the match
		// list that covers it.
		if b.currentID != 0 && !b.showingMatches {
			b.treePane.cycleTreeView()
		}
	case "c":
		if b.currentID != 0 && !b.showingMatches {
			b.treePane.collapseAllTreeNodes()
		}
	case "r":
		b.loadList()
	}
	return false
}
