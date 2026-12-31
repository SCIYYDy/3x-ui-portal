package ipguard

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/store"
)

const (
	defaultMaxBytesPerScan int64 = 8 * 1024 * 1024 // 8 MiB per scan cycle
	maxRecentLineHashes          = 256
)

// TailerState is an immutable cursor snapshot produced by ReadNewLines and committed
// ONLY after downstream SQLite persistence succeeds (prevents lost events or restart duplicates).
type TailerState struct {
	inode        uint64
	offset       int64
	initialized  bool
	recentHashes []string
	changed      bool
}

// LogTailer incrementally reads a firewall log file while keeping cursor updates transactional.
type LogTailer struct {
	path            string
	maxBytesPerScan int64

	inode           uint64
	offset          int64
	initialized     bool
	recentHashes    []string
	recentHashIndex map[string]struct{}
}

func NewLogTailer(path string) *LogTailer {
	return &LogTailer{
		path:            strings.TrimSpace(path),
		maxBytesPerScan: defaultMaxBytesPerScan,
		recentHashIndex: make(map[string]struct{}),
	}
}

func (t *LogTailer) Path() string {
	return t.path
}

// RestoreCursor loads a previously persisted cursor for the same log path.
func (t *LogTailer) RestoreCursor(cur store.IPGuardLogCursor) bool {
	if t.path == "" || cur.Path != t.path {
		return false
	}
	t.inode = cur.Inode
	t.offset = cur.Offset
	t.initialized = true
	t.recentHashes = nil
	t.recentHashIndex = make(map[string]struct{}, len(cur.RecentHashes))
	for _, h := range cur.RecentHashes {
		if h == "" {
			continue
		}
		if _, ok := t.recentHashIndex[h]; !ok {
			t.recentHashIndex[h] = struct{}{}
			t.recentHashes = append(t.recentHashes, h)
		}
	}
	if len(t.recentHashes) > maxRecentLineHashes {
		t.recentHashes = t.recentHashes[len(t.recentHashes)-maxRecentLineHashes:]
		t.rebuildHashIndex()
	}
	return true
}

// CommitState advances the in-memory tailer state after SQLite commit succeeds.
func (t *LogTailer) CommitState(st TailerState) {
	t.inode = st.inode
	t.offset = st.offset
	t.initialized = st.initialized
	t.recentHashes = append([]string(nil), st.recentHashes...)
	t.rebuildHashIndex()
}

// SnapshotCursor returns the current in-memory cursor state for SQLite persistence.
func (t *LogTailer) SnapshotCursor(lastEventTS *time.Time, now time.Time) store.IPGuardLogCursor {
	return t.SnapshotFromState(TailerState{
		inode:        t.inode,
		offset:       t.offset,
		initialized:  t.initialized,
		recentHashes: t.recentHashes,
	}, lastEventTS, now)
}

// SnapshotFromState converts a prepared TailerState into a persistable SQLite cursor.
func (t *LogTailer) SnapshotFromState(st TailerState, lastEventTS *time.Time, now time.Time) store.IPGuardLogCursor {
	hashes := make([]string, len(st.recentHashes))
	copy(hashes, st.recentHashes)
	return store.IPGuardLogCursor{
		Path:         t.path,
		Inode:        st.inode,
		Offset:       st.offset,
		LastEventTS:  lastEventTS,
		RecentHashes: hashes,
		UpdatedAt:    now.UTC(),
	}
}

// PrepareSkipExisting computes a cold-start EOF cursor without mutating in-memory state yet.
func (t *LogTailer) PrepareSkipExisting() (TailerState, error) {
	if t.path == "" {
		return TailerState{}, nil
	}
	info, err := os.Stat(t.path)
	if err != nil {
		return TailerState{}, err
	}
	f, err := os.Open(t.path)
	if err != nil {
		return TailerState{}, err
	}
	_ = f.Close()

	return TailerState{
		inode:       fileInode(info),
		offset:      info.Size(),
		initialized: true,
		changed:     true,
	}, nil
}

// ReadNewLines reads newly appended complete lines WITHOUT mutating t's cursor in place.
// Callers MUST persist events + SnapshotFromState(nextState) atomically, then call CommitState(nextState).
func (t *LogTailer) ReadNewLines() ([]string, TailerState, bool, error) {
	baseState := TailerState{
		inode:        t.inode,
		offset:       t.offset,
		initialized:  t.initialized,
		recentHashes: append([]string(nil), t.recentHashes...),
		changed:      false,
	}
	if t.path == "" {
		return nil, baseState, false, nil
	}

	f, err := os.Open(t.path)
	if err != nil {
		return nil, baseState, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, baseState, false, err
	}

	curInode := fileInode(info)
	curSize := info.Size()
	next := baseState
	rotated := false

	if !next.initialized {
		next.inode = curInode
		next.offset = curSize
		next.initialized = true
		next.changed = true
		return nil, next, false, nil
	}

	if (curInode != 0 && next.inode != 0 && curInode != next.inode) || curSize < next.offset {
		rotated = true
		next.inode = curInode
		next.offset = 0
		next.changed = true
	}

	if curSize <= next.offset {
		return nil, next, rotated, nil
	}

	skippedPartial := false
	if t.maxBytesPerScan > 0 && curSize-next.offset > t.maxBytesPerScan {
		next.offset = curSize - t.maxBytesPerScan
		skippedPartial = true
		next.changed = true
	}

	if _, err := f.Seek(next.offset, io.SeekStart); err != nil {
		return nil, baseState, rotated, err
	}

	var reader io.Reader = f
	if t.maxBytesPerScan > 0 {
		reader = io.LimitReader(f, t.maxBytesPerScan)
	}
	br := bufio.NewReaderSize(reader, 64*1024)

	var (
		lines       []string
		bytesRead   int64
		firstLine   = true
		dedupWindow = rotated
	)

	// Build a local hash ring copy so in-memory state stays untouched until CommitState.
	hashList := append([]string(nil), next.recentHashes...)
	hashIdx := make(map[string]struct{}, len(hashList))
	for _, h := range hashList {
		hashIdx[h] = struct{}{}
	}
	var prevHashes map[string]struct{}
	if dedupWindow && len(hashIdx) > 0 {
		prevHashes = make(map[string]struct{}, len(hashIdx))
		for k := range hashIdx {
			prevHashes[k] = struct{}{}
		}
	}

	for {
		line, readErr := br.ReadString('\n')
		if len(line) > 0 {
			if readErr == io.EOF && !strings.HasSuffix(line, "\n") {
				break
			}
			bytesRead += int64(len(line))
			if !(firstLine && skippedPartial) {
				trimmed := strings.TrimRight(line, "\r\n")
				if trimmed != "" {
					h := hashLogLine(trimmed)
					if dedupWindow && prevHashes != nil {
						if _, dup := prevHashes[h]; dup {
							firstLine = false
							if readErr != nil {
								break
							}
							continue
						}
					}
					if _, exists := hashIdx[h]; !exists {
						hashIdx[h] = struct{}{}
						hashList = append(hashList, h)
						if len(hashList) > maxRecentLineHashes {
							evict := hashList[0]
							hashList = hashList[1:]
							delete(hashIdx, evict)
						}
					}
					lines = append(lines, trimmed)
				}
			}
			firstLine = false
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			next.offset += bytesRead
			next.recentHashes = hashList
			next.changed = next.changed || bytesRead > 0
			return lines, next, rotated, readErr
		}
	}

	next.offset += bytesRead
	next.recentHashes = hashList
	next.changed = next.changed || bytesRead > 0
	return lines, next, rotated, nil
}

func (t *LogTailer) rebuildHashIndex() {
	t.recentHashIndex = make(map[string]struct{}, len(t.recentHashes))
	for _, h := range t.recentHashes {
		t.recentHashIndex[h] = struct{}{}
	}
}

func hashLogLine(line string) string {
	sum := sha256.Sum256([]byte(line))
	return hex.EncodeToString(sum[:12])
}
