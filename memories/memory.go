package memories

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/reusee/tai/blocks"
	"github.com/reusee/tai/generators"
	"github.com/reusee/tai/logs"
)

const TheoryOfMemory = `
Memory persistence is implemented as a per-model user profile stored in
ai-memory.json under the user config directory. Each profile entry records
the time, the model that produced it, and the learned items. The profile is
read into the system prompt so the model receives long-term context about the
user, and is updated after each generation round from memory blocks (or a
textual pseudo-call fallback) emitted by the model.

Block parsing scans every block in the output, not just the first, because a
memory block may be preceded by continue, shell, or summary blocks. Only the
memory kind is consumed; other blocks are skipped and the scan advances past
them. Unclosed blocks are also skipped during scanning. The memory block body
may carry both <memory-item> additions and <memory-delete> deletions. The
pseudo-call fallback extracts textual update_user_profile(...) and
delete_user_profile(...) calls when the model fails to use the memory block
format.

Memory updates carry two directions: additions and deletions. Additions come
first with deduplication and the surviving current items follow, so the
newest learning reads at the top of the profile. Deletions remove items by
exact string match and take precedence over additions emitted in the same
round: a contradictory add-and-delete pair for the same item resolves to
deleted. A deletion-only round still persists an entry, possibly with an
empty item list. Otherwise the deletion would be lost on the next read.

File access is guarded by an advisory lock: a writer takes an exclusive
kernel lock (flock) on the lock file, retrying with exponential backoff while
a concurrent writer holds it. The kernel drops the lock when the holder
exits, however it exits, so a lock left by a crashed writer never blocks a
later one; no PID liveness check is involved, because a reused PID would
misreport a dead holder as live and block every later update. The lock file
stays on disk as the rendezvous point every writer opens: removing it on
unlock would let one writer lock an unlinked inode while a later writer locks
a fresh file at the same path. Writes are atomic: content is written to a
temporary file and renamed over the target. The profile path may be a
symlink, in which case the symlink target is resolved so updates follow the
link.

AppendMemory owns the whole read-modify-write transaction: it holds the lock
while reading the latest profile, calls the supplied update callback once with
that profile's items for the model, and writes the result. Callers must not
read the profile separately to compute an update; doing so loses concurrent
additions.

A fact-only policy governs what is recorded: only information the user
explicitly expresses or that is confirmed by objective facts.
`

type Memory struct {
	Entries []*MemoryEntry
}

type MemoryEntry struct {
	Time  time.Time
	Model string
	Items []string
}

type CurrentMemory func() (*MemoryEntry, error)

type AppendMemory func(model string, update func(currentItems []string) []string) error

func (Module) Memory(
	getDefaultGenerator generators.GetDefaultGenerator,
) (CurrentMemory, AppendMemory) {

	const fileName = "ai-memory.json"

	resolvePath := sync.OnceValues(func() (string, error) {
		configDir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		p := filepath.Join(configDir, fileName)
		fi, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				return p, nil
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return "", err
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(p), target)
			}
			return target, nil
		}
		return p, nil
	})

	readMemory := func(path string) (*Memory, error) {
		content, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return &Memory{}, nil
			}
			return nil, err
		}
		var m Memory
		if err := json.NewDecoder(bytes.NewReader(content)).Decode(&m); err != nil {
			return nil, err
		}
		return &m, nil
	}

	writeMemory := func(path string, m *Memory) error {
		buf := new(bytes.Buffer)
		encoder := json.NewEncoder(buf)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(m); err != nil {
			return err
		}
		tmpFilePath := path + fmt.Sprintf(".%d.tmp", rand.Int64())
		if err := os.WriteFile(tmpFilePath, buf.Bytes(), 0644); err != nil {
			return err
		}
		if err := os.Rename(tmpFilePath, path); err != nil {
			os.Remove(tmpFilePath)
			return err
		}
		return nil
	}

	currentMemory := func() (*MemoryEntry, error) {
		generator, err := getDefaultGenerator()
		if err != nil {
			return nil, err
		}
		filePath, err := resolvePath()
		if err != nil {
			return nil, err
		}
		m, err := readMemory(filePath)
		if err != nil {
			return nil, err
		}
		if len(m.Entries) == 0 {
			return nil, nil
		}
		model := GetModelID(generator.Spec())
		for _, entry := range slices.Backward(m.Entries) {
			if entry.Model == model {
				return entry, nil
			}
		}
		return nil, nil
	}

	appendMemory := func(model string, update func(currentItems []string) []string) error {
		filePath, err := resolvePath()
		if err != nil {
			return err
		}
		lockFilePath := filePath + ".lock"

		// Lock acquisition is delegated to acquireMemoryLock so the lock
		// policy is unit-testable. See TheoryOfMemory.
		const maxRetries = 20
		const baseDelay = 100 * time.Millisecond
		const maxDelay = 2 * time.Second
		unlock, err := acquireMemoryLock(lockFilePath, maxRetries, baseDelay, maxDelay)
		if err != nil {
			return err
		}
		defer unlock()

		m, err := readMemory(filePath)
		if err != nil {
			return err
		}
		var currentItems []string
		for _, entry := range slices.Backward(m.Entries) {
			if entry.Model == model {
				currentItems = entry.Items
				break
			}
		}
		entry := &MemoryEntry{
			Time:  time.Now(),
			Model: model,
			Items: update(currentItems),
		}
		m.Entries = append(m.Entries, entry)
		if err := writeMemory(filePath, m); err != nil {
			return err
		}
		return nil
	}

	return currentMemory, appendMemory
}

// acquireMemoryLock acquires the advisory lock at lockFilePath and returns
// the unlock function. The lock is an exclusive kernel lock (flock) on the
// lock file, so the kernel releases it when the holder exits, however it
// exits: a lock left by a crashed or killed writer never blocks a later
// writer, and no PID liveness check or stale-file cleanup is involved. The
// lock file stays on disk after unlock; it is the rendezvous point every
// writer opens. A concurrent holder is respected, retrying with exponential
// backoff up to maxRetries attempts before failing. See TheoryOfMemory.
func acquireMemoryLock(lockFilePath string, maxRetries int, baseDelay, maxDelay time.Duration) (func(), error) {
	f, err := os.OpenFile(lockFilePath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open lock file: %w", err)
	}
	for attempt := range maxRetries {
		locked, err := tryLockFile(f)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("failed to lock %s: %w", filepath.Base(lockFilePath), err)
		}
		if locked {
			return func() { unlockFile(f) }, nil
		}
		if attempt < maxRetries-1 {
			delay := min(baseDelay*time.Duration(1<<uint(attempt)), maxDelay)
			time.Sleep(delay)
		}
	}
	f.Close()
	return nil, fmt.Errorf("failed to acquire lock for %s after %d attempts", filepath.Base(lockFilePath), maxRetries)
}

type memoryRoot struct {
	Items   []string `xml:"memory-item"`
	Deletes []string `xml:"memory-delete"`
}

// memoryUpdate is the parsed result of one assistant output: items to add
// to the profile and items to delete from it. See TheoryOfMemory.
type memoryUpdate struct {
	Adds    []string
	Deletes []string
}

func parseMemoryUpdate(text string) (memoryUpdate, error) {
	var update memoryUpdate
	content := []byte(text)
	for {
		block, _, end, ok, err := blocks.ParseFirstBlock(content)
		if err != nil {
			// Unclosed block: skip past the opening marker and continue
			// scanning for a memory block. See TheoryOfMemory.
			if end > 0 && end <= len(content) {
				content = content[end:]
				continue
			}
			return memoryUpdate{}, err
		}
		if !ok {
			return update, nil
		}
		if block.Kind == "memory" {
			var mem memoryRoot
			if err := xml.Unmarshal([]byte(block.Body), &mem); err != nil {
				return memoryUpdate{}, err
			}
			update.Adds = append(update.Adds, mem.Items...)
			update.Deletes = append(update.Deletes, mem.Deletes...)
		}
		// Skip non-memory blocks (e.g., continue, shell, summary) and
		// continue scanning for a memory block. Without this, a memory
		// block preceded by any other block would be silently missed.
		content = content[end:]
	}
}

// UpdateMemoryFromBlock is a dscope-provided function that extracts memory
// additions and deletions from memory blocks and textual pseudo-calls in the
// assistant output, then merges them with the current profile and persists
// the result. The dscope-provided dependency (AppendMemory) is injected at
// provider resolution time; only the runtime values (model, assistantText)
// are passed as function arguments. See TheoryOfMemory.
type UpdateMemoryFromBlock func(model string, assistantText string) error

func (Module) UpdateMemoryFromBlock(
	appendMemory AppendMemory,
	logger logs.Logger,
) UpdateMemoryFromBlock {
	return func(model string, assistantText string) error {
		update, err := parseMemoryUpdate(assistantText)
		if err != nil {
			return err
		}

		// Pseudo-call recovery: detect textual update_user_profile(...)
		// and delete_user_profile(...) calls that the model emits instead
		// of using the memory block format. See TheoryOfMemory.
		update.Adds = append(update.Adds, parsePseudoCallItems(assistantText)...)
		update.Deletes = append(update.Deletes, parsePseudoCallDeletes(assistantText)...)

		if len(update.Adds) == 0 && len(update.Deletes) == 0 {
			return nil
		}

		update.Adds = deduplicateStrings(update.Adds)
		update.Deletes = deduplicateStrings(update.Deletes)

		var finalItems []string
		if err := appendMemory(model, func(currentItems []string) []string {
			finalItems = mergeMemoryItems(currentItems, update)
			return finalItems
		}); err != nil {
			logger.ErrorContext(context.Background(), "memory: write failed",
				"model", model,
				"items", len(finalItems),
				"err", err,
			)
			return err
		}
		logger.InfoContext(context.Background(), "memory updated",
			"model", model,
			"items", len(finalItems),
		)
		return nil
	}
}

// deduplicateStrings returns items with duplicates removed, preserving the
// first occurrence of each item.
func deduplicateStrings(items []string) []string {
	seen := make(map[string]bool, len(items))
	var ret []string
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			ret = append(ret, item)
		}
	}
	return ret
}

// mergeMemoryItems merges one update into the current item list: additions
// come first, then surviving current items. Deletion takes precedence over
// addition in the same round. See TheoryOfMemory.
func mergeMemoryItems(currentItems []string, update memoryUpdate) []string {
	deleteSet := make(map[string]bool, len(update.Deletes))
	for _, item := range update.Deletes {
		deleteSet[item] = true
	}
	ret := []string{}
	for _, item := range update.Adds {
		if !deleteSet[item] && !slices.Contains(ret, item) {
			ret = append(ret, item)
		}
	}
	for _, item := range currentItems {
		if !deleteSet[item] && !slices.Contains(ret, item) {
			ret = append(ret, item)
		}
	}
	return ret
}

var pseudoCallRegex = regexp.MustCompile(`update_user_profile\s*\(\s*(?:items\s*[=:])?\s*(\[(?:"[^"]*"|'[^']*'|[^\[\]"'])*\])\s*\)`)

var deletePseudoCallRegex = regexp.MustCompile(`delete_user_profile\s*\(\s*(?:items\s*[=:])?\s*(\[(?:"[^"]*"|'[^']*'|[^\[\]"'])*\])\s*\)`)

var quotedItemRegex = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)

// extractQuotedItems finds every match of a pseudo-call regex in text and
// extracts the quoted items from the captured array argument. It handles
// both double-quoted and single-quoted strings. See TheoryOfMemory.
func extractQuotedItems(regex *regexp.Regexp, text string) []string {
	matches := regex.FindAllStringSubmatch(text, -1)
	var items []string
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		quotedMatches := quotedItemRegex.FindAllStringSubmatch(match[1], -1)
		for _, qm := range quotedMatches {
			if len(qm) >= 3 {
				if qm[1] != "" {
					items = append(items, qm[1])
				} else if qm[2] != "" {
					items = append(items, qm[2])
				}
			}
		}
	}
	return items
}

// parsePseudoCallItems scans text for textual update_user_profile(...)
// pseudo-calls and extracts the quoted items from the array argument.
// This is a fallback for when the model fails to use the memory block
// format and instead writes the call as plain text. The extraction
// handles both double-quoted and single-quoted strings, matching the
// robustness requirements described in TheoryOfMemory.
func parsePseudoCallItems(text string) []string {
	return extractQuotedItems(pseudoCallRegex, text)
}

// parsePseudoCallDeletes scans text for textual delete_user_profile(...)
// pseudo-calls and extracts the quoted items to delete from the array
// argument. It is the deletion counterpart of parsePseudoCallItems.
// See TheoryOfMemory.
func parsePseudoCallDeletes(text string) []string {
	return extractQuotedItems(deletePseudoCallRegex, text)
}

// GetModelID derives a stable model identifier from a generator spec,
// preferring the family name and falling back to the model name.
func GetModelID(spec generators.Spec) string {
	if spec.Family != "" {
		return filepath.Base(spec.Family)
	}
	return filepath.Base(spec.Model)
}
