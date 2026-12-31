package changes

import (
	"iter"
	"maps"

	"github.com/reusee/tai/generators"
)

const TheoryOfFileStoreBinding = `
The generator state is bound to the in-memory file store: the binding is a
State wrapper holding the store and a checkpoint into the store's version
history, so generating from a rolled-back state rolls the store back to the
same version. Without the binding the store is a side channel that no state
rollback reaches: a retry from an earlier state, or an idle handler
returning an earlier state, would leave pending modifications behind that
the rolled-back state no longer knows about.

Every pending modification (WriteFile, Remove, Rename, Reset) records a
version: a shallow snapshot of the pending file map. memoryFile values are
immutable after creation, so the shallow copy is a full snapshot. A state's
checkpoint is the version current when the state was bound; AppendContent
and Flush preserve the checkpoint unchanged, because a failed attempt's
changes must not become the retry's baseline.

The generator phase owns the rollback: before it calls the generator, it
rolls the bound store back to the version the input state carries.
Generating from a state therefore discards every pending modification
applied after that state, so a retry from the pre-attempt state discards
the failed attempt's changes along with its output. A generator-internal
retry takes the same rollback: Retrier.Do restarts a failed attempt from
the original input state, so before the next attempt it rolls the store
bound to the failed attempt's returned state back to that state's version.

Flush is the commit to disk: it writes the pending modifications, clears
the pending map, and records the resulting version as the committed one. A
rollback never goes behind the committed version — flushed content lives
on disk and cannot be discarded — so the guarantee is that pending
(unflushed) modifications follow the state, never that a completed flush
is undone. Session originals are untouched by rollback: they feed Diffs
and always describe the pre-session files.

A run without a file store leaves its states unbound; the generator phase's
rollback finds no binding and does nothing.
`

// FileStoreCheckpoint identifies a recorded version of a MemoryStore's
// pending modifications. See TheoryOfFileStoreBinding.
type FileStoreCheckpoint int

// Checkpoint returns the current version of the store's pending
// modifications. See TheoryOfFileStoreBinding.
func (s *MemoryStore) Checkpoint() FileStoreCheckpoint {
	if len(s.history) == 0 {
		return 0
	}
	return FileStoreCheckpoint(len(s.history) - 1)
}

// recordVersion snapshots the pending modifications as a new version.
// The snapshot is a shallow copy of the map: memoryFile values are never
// mutated after creation, so the copy is a full snapshot. See
// TheoryOfFileStoreBinding.
func (s *MemoryStore) recordVersion() {
	s.history = append(s.history, maps.Clone(s.files))
}

// RollbackTo restores the pending modifications recorded at version cp.
// A version above the current one and a negative version are ignored. A
// version older than the last Flush is raised to the committed one: the
// flushed changes live on disk and cannot be discarded. See
// TheoryOfFileStoreBinding.
func (s *MemoryStore) RollbackTo(cp FileStoreCheckpoint) {
	if cp < s.committed {
		cp = s.committed
	}
	v := int(cp)
	if v < 0 || v >= len(s.history)-1 {
		return
	}
	s.files = maps.Clone(s.history[v])
	s.history = s.history[:v+1]
}

// StateWithFileStore binds a generator state to a MemoryStore: the state
// carries a checkpoint into the store's version history, so rolling the
// state back rolls the store's pending modifications back to the same
// version. AppendContent and Flush preserve the checkpoint unchanged; a
// rollback never goes behind the last Flush, so the checkpoint stays the
// bind-time version while flushed changes remain on disk. See
// TheoryOfFileStoreBinding.
type StateWithFileStore struct {
	upstream   generators.State
	store      *MemoryStore
	checkpoint FileStoreCheckpoint
}

var _ generators.State = StateWithFileStore{}

// NewStateWithFileStore wraps state with a binding to store at the store's
// current version. See TheoryOfFileStoreBinding.
func NewStateWithFileStore(state generators.State, store *MemoryStore) generators.State {
	if state == nil || store == nil {
		return state
	}
	return StateWithFileStore{
		upstream:   state,
		store:      store,
		checkpoint: store.Checkpoint(),
	}
}

// BindFileStore binds state to store at the store's current version unless
// the state already carries a binding: an existing binding holds the
// state's own historical checkpoint and must survive. See
// TheoryOfFileStoreBinding.
func BindFileStore(state generators.State, store *MemoryStore) generators.State {
	if state == nil || store == nil {
		return state
	}
	if _, ok := generators.As[StateWithFileStore](state); ok {
		return state
	}
	return NewStateWithFileStore(state, store)
}

// Rollback rolls the bound store back to the state's checkpoint. See
// TheoryOfFileStoreBinding.
func (s StateWithFileStore) Rollback() {
	if s.store != nil {
		s.store.RollbackTo(s.checkpoint)
	}
}

func (s StateWithFileStore) Contents() iter.Seq[*generators.Content] {
	return s.upstream.Contents()
}

func (s StateWithFileStore) SystemPrompt() string {
	return s.upstream.SystemPrompt()
}

func (s StateWithFileStore) Functions() iter.Seq[*generators.Function] {
	return s.upstream.Functions()
}

func (s StateWithFileStore) AppendContent(content *generators.Content) (generators.State, error) {
	upstream, err := s.upstream.AppendContent(content)
	if err != nil {
		// The error path still returns a bound state: the partial
		// upstream result and the binding survive, so the retry gate
		// reads the content increase from it and a retry rolls the
		// store back to this state's checkpoint. A nil state would
		// discard the session. See generators.TheoryOfStateImmutability.
		if upstream == nil {
			upstream = s.upstream
		}
		return StateWithFileStore{upstream: upstream, store: s.store, checkpoint: s.checkpoint}, err
	}
	return StateWithFileStore{upstream: upstream, store: s.store, checkpoint: s.checkpoint}, nil
}

func (s StateWithFileStore) Flush() (generators.State, error) {
	upstream, err := s.upstream.Flush()
	if err != nil {
		if upstream == nil {
			upstream = s.upstream
		}
		return StateWithFileStore{upstream: upstream, store: s.store, checkpoint: s.checkpoint}, err
	}
	return StateWithFileStore{upstream: upstream, store: s.store, checkpoint: s.checkpoint}, nil
}

func (s StateWithFileStore) Unwrap() generators.State {
	return s.upstream
}
