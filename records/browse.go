package records

import (
	"fmt"

	"github.com/reusee/tai/tree"
)

const TheoryOfSessionBrowsing = `
Session browsing theory:
- The recorded sessions and their trees are read through the dscope
  functions, so a browser consumes them without a text rendering in
  between: ListSessionInfos returns the session list as data — every
  session, most recent first — and LoadSessionTree reconstructs one
  session's tree from its recorded operation stream with
  tree.ReplayTolerant, the same tree a live session's Tree tab renders. A
  stream the tree cannot fully apply still yields every operation that
  applied, and the skipped ones travel beside the tree as its reason (see
  tree.TheoryOfReplayTolerance).
- The session info carries a chat preview, so a record list identifies a
  session by what was asked: the user inputs — the user-authored
  message::user nodes, the program's feedback nodes excluded — reduce to
  one bounded line each, the fenced chat input the ai command wraps
  taking precedence over the node's first line, and the preview joins
  the first inputs with an ellipsis for the ones it leaves out.
- The list stays cheap as the database grows: no read scans the operation
  stream. The session page carries one indexed operation count per
  session, and the preview reads the user inputs of the listed sessions
  through the user-input index. A scan would make the browse start wait
  on the database's size, because each recorded row carries a session's
  full content.
- SearchRecordNodes extends the same data view across every recorded
  session: it answers a keyword with the nodes whose content or metadata
  matches, each naming its session and node, so a browser opens the
  record and jumps there. See TheoryOfGlobalRecordSearch.
- The command-line listing keeps its own rendering; it renders the
  same data the browser reads, so the two views cannot disagree.
- A session row is written with its first operation, so a listed session
  carries at least one operation and always reconstructs a tree (see
  TheoryOfRecordedSessionLazyStart). A legacy row without operations has
  no tree: LoadSessionTree reports it as an error instead of returning an
  empty tree, because an empty tree would hide the reason from the
  caller, and the browser opens such a record to the pane that states the
  reason (cmd/tai.TheoryOfRecordOpenFailure).
`

// sessionPageSQL reads the record list's session page: the session rows
// with their operation counts. The count is one index range per session,
// so the page never aggregates the whole operation stream. See
// TheoryOfSessionBrowsing.
const sessionPageSQL = `
SELECT s.id, s.command, s.command_line, s.start_time, COALESCE(s.end_time, ''), s.status, COALESCE(s.error, ''),
    (SELECT COUNT(*) FROM tree_ops o WHERE o.session_id = s.id)
FROM sessions s
ORDER BY s.id DESC
LIMIT ?`

// sessionInfos reads the recorded sessions, most recent first, with each
// session's operation count and chat preview; a non-positive limit reads
// every session. Both reads are index bounded: the count comes from the
// per-session operation index and the preview from the user-input index,
// so a browse start never scans the operation stream. See
// TheoryOfSessionBrowsing.
func sessionInfos(recorder *Recorder, limit int) ([]SessionInfo, error) {
	if recorder == nil || recorder.db == nil {
		return nil, fmt.Errorf("session database not available")
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := recorder.db.Query(sessionPageSQL, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var infos []SessionInfo
	for rows.Next() {
		var info SessionInfo
		if err := rows.Scan(
			&info.ID, &info.Command, &info.CommandLine, &info.StartTime,
			&info.EndTime, &info.Status, &info.Error, &info.OpCount,
		); err != nil {
			return nil, err
		}
		infos = append(infos, info)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := attachSessionChats(recorder, infos, limit); err != nil {
		return nil, err
	}
	return infos, nil
}

// ListSessionInfos returns the recorded sessions as data, most recent
// first. The recorder is bound from the dscope scope, so callers pass no
// arguments. See TheoryOfSessionBrowsing.
type ListSessionInfos func() ([]SessionInfo, error)

func (Module) ListSessionInfos(recorder *Recorder) ListSessionInfos {
	return func() ([]SessionInfo, error) {
		return sessionInfos(recorder, 0)
	}
}

// LoadSessionTree reconstructs a recorded session's tree from its
// operation stream, so a browser renders the same tree the live Tree tab
// renders. The recorder is bound from the dscope scope.
// See TheoryOfSessionBrowsing and tree.TheoryOfOperationLog.
type LoadSessionTree func(sessionID int64) (*tree.Tree, error)

// LoadSessionTree resolves the reconstructor of one recorded session. A
// session whose stream holds operations the tree cannot apply still yields a
// tree: the reconstruction carries every operation that applied, and the
// skipped operations are returned beside it as the error, so a viewer renders
// the record and states the reason instead of refusing the whole session. A
// record without any operation has no tree, and the error states why. See
// tree.TheoryOfReplayTolerance.
func (Module) LoadSessionTree(recorder *Recorder) LoadSessionTree {
	return func(sessionID int64) (*tree.Tree, error) {
		if recorder == nil || recorder.db == nil {
			return nil, fmt.Errorf("session database not available")
		}
		ops, err := loadOps(recorder, sessionID)
		if err != nil {
			return nil, err
		}
		if len(ops) == 0 {
			return nil, fmt.Errorf("session %d has no recorded operations", sessionID)
		}
		tr, problems := tree.ReplayTolerant(ops)
		if len(problems) > 0 {
			return tr, problems
		}
		return tr, nil
	}
}
