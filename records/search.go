package records

import (
	"fmt"
	"strings"

	"github.com/reusee/tai/tree"
)

const TheoryOfGlobalRecordSearch = `
Global record search theory:
- The search spans every recorded session. The record browser runs it
  from the record list, the view that stands for all records; an opened
  record searches its own tree instead (TheoryOfRecordLocalSearch),
  because a reader inside one record asks about that record while a
  reader at the list remembers a phrase without remembering the session
  that wrote it. The keyword is matched against a node's content and its
  metadata — name, type, author — the fields the Tree tab's own search
  reads (cmd/tai.TheoryOfTreeSearch), with case folding this search adds
  because a hunted phrase is not remembered by its capitalization.
- The match unit is the node, not the substring: a list entry names one
  node of one session and jumps there. A node with five matching lines
  lists once; the entry's preview carries the first matching content
  line, and a metadata-only match previews the node's first content
  line.
- The database narrows the sessions and the replay decides. A LIKE over
  the operation stream says only which sessions ever wrote the text, so
  it selects the candidates — one query instead of a replay of every
  record — while tree.ReplayTolerant rebuilds each candidate's applied
  history and the walk reports what the session holds now: a node written
  and later deleted matches the query and not the search, and a node whose
  content changed matches the content it ended with. SQLite folds ASCII
  only, so an operation with non-ASCII text also stays a candidate; the
  replay's Unicode case folding, not SQLite, decides whether it matches.
- A session is never skipped because its stream diverges: the
  reconstruction carries every operation that applied, so one unusable
  operation must hide neither the rest of that record nor every other
  match (see tree.TheoryOfReplayTolerance). Matches are ordered most
  recent session first and, within a session, in tree order, so the
  newest record reads at the top of the list.
- An empty keyword searches nothing: the answer is an empty list, not
  every node of every session.
`

const TheoryOfRecordLocalSearch = `
Local record search theory:
- A search inside one opened record answers within that record. The
  scope is the record's replayed tree, not the database: the tree is
  what the reader sees, so every match sits in the structure on screen
  and a jump needs no load.
- The match rule is the global search's rule — content first, then the
  node's metadata, with the same case folding — because one keyword must
  mean one thing wherever it is typed. The entries carry no session
  command or start time: the list answers one record, so a row that
  repeated them would restate what the view already holds.
- The match list a local search fills closes back to the record's tree,
  not to the record list, so the reader keeps the record that answered
  the question.
`

// RecordSearchMatch is one recorded node a record search matched — the
// global search over every session or the local search inside one record:
// the session that wrote it, the node's identity, and where the keyword was
// found. ContentLine is the 0-based matched content line, or -1 for a
// metadata-only match; Preview carries the matched line, or the node's
// first content line for a metadata-only match. Command and StartTime are
// filled by the global search alone.
// See TheoryOfGlobalRecordSearch and TheoryOfRecordLocalSearch.
type RecordSearchMatch struct {
	SessionID   int64
	Command     string
	StartTime   string
	NodeName    string
	NodeType    tree.Type
	NodeAuthor  tree.Author
	ContentLine int
	Preview     string
}

// SearchRecordNodes searches every recorded session's tree for nodes whose
// content or metadata contains the keyword, most recent session first.
// The recorder is bound from the dscope scope, so callers pass only the
// keyword. See TheoryOfGlobalRecordSearch.
type SearchRecordNodes func(keyword string) ([]RecordSearchMatch, error)

func (Module) SearchRecordNodes(recorder *Recorder) SearchRecordNodes {
	return func(keyword string) ([]RecordSearchMatch, error) {
		return searchRecordNodes(recorder, keyword)
	}
}

// searchRecordNodes is the package-level implementation behind the
// SearchRecordNodes dscope function type, so a test calls it directly.
// See TheoryOfGlobalRecordSearch.
func searchRecordNodes(recorder *Recorder, keyword string) ([]RecordSearchMatch, error) {
	if recorder == nil || recorder.db == nil {
		return nil, fmt.Errorf("session database not available")
	}
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, nil
	}
	pattern := "%" + escapeLikePattern(strings.ToLower(keyword)) + "%"
	rows, err := recorder.db.Query(`
SELECT s.id, s.command, s.start_time
FROM sessions s
WHERE EXISTS (
    SELECT 1 FROM tree_ops o
    WHERE o.session_id = s.id
      AND `+keywordFilterSQL+`
)
ORDER BY s.id DESC`, pattern, pattern, pattern, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type candidate struct {
		id      int64
		command string
		start   string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.command, &c.start); err != nil {
			return nil, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var matches []RecordSearchMatch
	for _, c := range candidates {
		ops, err := loadOps(recorder, c.id)
		if err != nil {
			continue
		}
		// The reconstruction is tolerant: one unusable operation must
		// not hide the rest of the record from the search. The skipped
		// operations are the loader's diagnosis, not the search's. See
		// tree.TheoryOfReplayTolerance.
		tr, _ := tree.ReplayTolerant(ops)
		for _, m := range SearchRecordTree(c.id, tr, keyword) {
			m.Command = c.command
			m.StartTime = c.start
			matches = append(matches, m)
		}
	}
	return matches, nil
}

// SearchRecordTree searches one record's replayed tree for nodes whose
// content or metadata contains the keyword, in tree order. The matches
// carry the session id and the node's identity; Command and StartTime stay
// empty because the list answers that one record.
// See TheoryOfRecordLocalSearch.
func SearchRecordTree(sessionID int64, tr *tree.Tree, keyword string) []RecordSearchMatch {
	if tr == nil {
		return nil
	}
	folded := strings.ToLower(strings.TrimSpace(keyword))
	if folded == "" {
		return nil
	}
	var matches []RecordSearchMatch
	for _, n := range tr.Filter(func(n *tree.Node) bool { return n.Type != tree.TypeRoot }) {
		line, preview, ok := recordNodeMatch(n, folded)
		if !ok {
			continue
		}
		matches = append(matches, RecordSearchMatch{
			SessionID:   sessionID,
			NodeName:    n.Name,
			NodeType:    n.Type,
			NodeAuthor:  n.Author,
			ContentLine: line,
			Preview:     preview,
		})
	}
	return matches
}

// keywordFilterSQL is the SQL predicate that decides whether one recorded
// operation can carry the keyword: the operation's name, type, author, or
// content matches, or one of those fields contains non-ASCII text. The caller
// passes the LIKE pattern four times, in name, type, author, and content
// order. The ESCAPE clause declares the backslash by code point — CHAR(92) —
// the character escapeLikePattern prefixes, so the SQL text carries no
// backslash inside a quoted literal. SQLite's LOWER folds ASCII only, while
// replay applies Go's Unicode case folding. Keeping every non-ASCII operation
// as a candidate prevents that difference from hiding a match; the replayed
// node filter remains decisive. The xpath record query reads the record
// documents and does not use this predicate (TheoryOfRecordDocuments).
// See TheoryOfGlobalRecordSearch.
const keywordFilterSQL = `(LOWER(o.name) LIKE ? ESCAPE CHAR(92)
        OR LOWER(o.type) LIKE ? ESCAPE CHAR(92)
        OR LOWER(o.author) LIKE ? ESCAPE CHAR(92)
        OR LOWER(o.content) LIKE ? ESCAPE CHAR(92)
        OR LENGTH(o.name) <> LENGTH(CAST(o.name AS BLOB))
        OR LENGTH(o.type) <> LENGTH(CAST(o.type AS BLOB))
        OR LENGTH(o.author) <> LENGTH(CAST(o.author AS BLOB))
        OR LENGTH(o.content) <> LENGTH(CAST(o.content AS BLOB)))`

// escapeLikePattern escapes the LIKE metacharacters of one keyword, so a
// "%" or "_" the user typed matches itself instead of every node.
func escapeLikePattern(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// recordNodeMatch reports whether one recorded node matches the folded
// keyword: its content line by line first, then its metadata. line is the
// 0-based matched content line, or -1 for a metadata-only match; preview is
// the matched line, or the node's first content line.
// See TheoryOfGlobalRecordSearch.
func recordNodeMatch(n *tree.Node, foldedKeyword string) (line int, preview string, ok bool) {
	lines := recordContentLines(n.Content)
	for i, text := range lines {
		if strings.Contains(strings.ToLower(text), foldedKeyword) {
			return i, text, true
		}
	}
	for _, field := range []string{n.Name, string(n.Type), string(n.Author)} {
		if !strings.Contains(strings.ToLower(field), foldedKeyword) {
			continue
		}
		if len(lines) > 0 {
			return -1, lines[0], true
		}
		return -1, "", true
	}
	return 0, "", false
}

// recordContentLines returns a node's content as lines with leading blank
// lines dropped, the normalization the Tree tab's preview applies
// (cmd/tai.treeContentLines): a prompt constant often begins with a newline
// after the Go raw-string backtick, so a blank first line must not hide the
// content from the preview.
func recordContentLines(content string) []string {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	return lines[i:]
}
