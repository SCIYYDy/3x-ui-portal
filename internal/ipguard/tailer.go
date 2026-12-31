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

// LogTailer incrementally reads a firewall log file while persisting cursor state
// (inode + offset + recent tail hashes) to handle restarts, rotations, and truncations safely.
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

// SnapshotCursor returns the current cursor state for SQLite persistence.
func (t *LogTailer) SnapshotCursor(lastEventTS *time.Time, now time.Time) store.IPGuardLogCursor {
	hashes := make([]string, len(t.recentHashes))
	copy(hashes, t.recentHashes)
	return store.IPGuardLogCursor{
		Path:         t.path,
		Inode:        t.inode,
		Offset:       t.offset,
		LastEventTS:  lastEventTS,
		RecentHashes: hashes,
		UpdatedAt:    now.UTC(),
	}
}

// SkipExisting seeks to current EOF so cold startup never ingests pre-existing historical logs.
func (t *LogTailer) SkipExisting() error {
	if t.path == "" {
		return nil
	}
	info, err := os.Stat(t.path)
	if err != nil {
		return err
	}
	// Verify file is actually readable (e.g. non-root container UID 10001 read permission check).
	f, err := os.Open(t.path)
	if err != nil {
		return err
	}
	_ = f.Close()

	t.inode = fileInode(info)
	t.offset = info.Size()
	t.initialized = true
	return nil
}

// ReadNewLines reads newly appended complete lines since the last cursor position.
// On log rotation (inode change) or copytruncate (file shrank), offset resets to 0 and
// any replayed lines matching recent tail hashes from the previous file are skipped.
func (t *LogTailer) ReadNewLines() ([]string, bool, error) {
	if t.path == "" {
		return nil, false, nil
	}
	f, err := os.Open(t.path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}

	curInode := fileInode(info)
	curSize := info.Size()
	rotated := false

	if !t.initialized {
		// Cold start safety: skip historical content rather than replaying old logs.
		t.inode = curInode
		t.offset = curSize
		t.initialized = true
		return nil, false, nil
	}

	if (curInode != 0 && t.inode != 0 && curInode != t.inode) || curSize < t.offset {
		rotated = true
		t.inode = curInode
		t.offset = 0
	}

	if curSize <= t.offset {
		return nil, rotated, nil
	}

	skippedPartial := false
	if t.maxBytesPerScan > 0 && curSize-t.offset > t.maxBytesPerScan {
		t.offset = curSize - t.maxBytesPerScan
		skippedPartial = true
	}

	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil, rotated, err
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

	// Capture old hash set snapshot for rotation/truncation replay deduplication.
	var prevHashes map[string]struct{}
	if dedupWindow && len(t.recentHashIndex) > 0 {
		prevHashes = make(map[string]struct{}, len(t.recentHashIndex))
		for k := range t.recentHashIndex {
			prevHashes[k] = struct{}{}
		}
	}

	for {
		line, readErr := br.ReadString('\n')
		if len(line) > 0 {
			// If EOF reached mid-line without trailing '\n', do not advance past partial line.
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
					t.recordHash(h)
					lines = append(lines, trimmed)
				}
			}
			firstLine = false
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			t.offset += bytesRead
			return lines, rotated, readErr
		}
	}

	t.offset += bytesRead
	return lines, rotated, nil
}

func (t *LogTailer) recordHash(h string) {
	if t.recentHashIndex == nil {
		t.recentHashIndex = make(map[string]struct{})
	}
	if _, exists := t.recentHashIndex[h]; exists {
		return
	}
	t.recentHashIndex[h] = struct{}{}
	t.recentHashes = append(t.recentHashes, h)
	if len(t.recentHashes) > maxRecentLineHashes {
		evict := t.recentHashes[0]
		t.recentHashes = t.recentHashes[1:]
		delete(t.recentHashIndex, evict)
	}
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
