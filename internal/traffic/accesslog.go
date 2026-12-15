package traffic

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const defaultAccessLogMaxBytesPerScan int64 = 16 * 1024 * 1024 // 16 MiB cap per cycle

// AccessLogTailer incrementally reads Nginx combined or Caddy JSON access logs
// using inode + byte offset, safely handling log rotation and truncation.
type AccessLogTailer struct {
	mu              sync.Mutex
	path            string
	maxBytesPerScan int64
	inode           uint64
	offset          int64
	initialized     bool
}

func NewAccessLogTailer(path string) *AccessLogTailer {
	return &AccessLogTailer{
		path:            strings.TrimSpace(path),
		maxBytesPerScan: defaultAccessLogMaxBytesPerScan,
	}
}

func (t *AccessLogTailer) Path() string {
	return t.path
}

// SkipExisting seeks to the current end of file so startup does not ingest historical logs.
func (t *AccessLogTailer) SkipExisting() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path == "" {
		return nil
	}
	info, err := os.Stat(t.path)
	if err != nil {
		return err
	}
	t.inode = fileInode(info)
	t.offset = info.Size()
	t.initialized = true
	return nil
}

// ScanInto reads newly appended log lines since the last scan and records them into agg.
func (t *AccessLogTailer) ScanInto(agg *BucketAggregator, now time.Time) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path == "" {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	f, err := os.Open(t.path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return 0, err
	}

	curInode := fileInode(info)
	curSize := info.Size()

	// Detect log rotation (inode changed) or copytruncate (file shrank).
	if !t.initialized {
		t.inode = curInode
		t.offset = 0
		t.initialized = true
	} else if (curInode != 0 && t.inode != 0 && curInode != t.inode) || curSize < t.offset {
		t.inode = curInode
		t.offset = 0
	}

	if curSize <= t.offset {
		return 0, nil
	}

	skippedPartial := false
	if t.maxBytesPerScan > 0 && curSize-t.offset > t.maxBytesPerScan {
		t.offset = curSize - t.maxBytesPerScan
		skippedPartial = true
	}

	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return 0, err
	}

	var reader io.Reader = f
	if t.maxBytesPerScan > 0 {
		reader = io.LimitReader(f, t.maxBytesPerScan)
	}
	br := bufio.NewReaderSize(reader, 64*1024)

	var bytesRead int64
	var parsedCount int
	firstLine := true

	for {
		line, readErr := br.ReadString('\n')
		if len(line) > 0 {
			bytesRead += int64(len(line))
			if !(firstLine && skippedPartial) {
				if ip, reqPath, size, ok := ParseAccessLogLine(line); ok && size > 0 {
					normPath := NormalizeLogPath(reqPath)
					agg.Record(TopItemDelta{
						Category:   CategoryProxyAccess,
						ItemKey:    ip + "|" + normPath,
						SourceIP:   ip,
						Target:     normPath,
						TxBytes:    size,
						TotalBytes: size,
						ConnCount:  1,
						SeenAt:     now,
					})
					parsedCount++
				}
			}
			firstLine = false
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			t.offset += bytesRead
			return parsedCount, readErr
		}
	}

	t.offset += bytesRead
	return parsedCount, nil
}

// ParseAccessLogLine parses either a Caddy JSON log line or an Nginx combined/common log line.
func ParseAccessLogLine(line string) (sourceIP, reqPath string, bytesSent int64, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return "", "", 0, false
	}
	if trimmed[0] == '{' {
		return parseCaddyJSONLogLine(trimmed)
	}
	return parseNginxCombinedLogLine(trimmed)
}

func parseCaddyJSONLogLine(line string) (string, string, int64, bool) {
	var rec struct {
		Size    int64 `json:"size"`
		Request struct {
			ClientIP   string              `json:"client_ip"`
			RemoteIP   string              `json:"remote_ip"`
			RemoteAddr string              `json:"remote_addr"`
			URI        string              `json:"uri"`
			Headers    map[string][]string `json:"headers"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		return "", "", 0, false
	}
	if rec.Size <= 0 {
		return "", "", 0, false
	}

	ip := extractHeaderIP(rec.Request.Headers)
	if ip == "" {
		ip = cleanIPString(rec.Request.ClientIP)
	}
	if ip == "" {
		ip = cleanIPString(rec.Request.RemoteIP)
	}
	if ip == "" {
		ip = cleanIPString(rec.Request.RemoteAddr)
	}
	if ip == "" {
		return "", "", 0, false
	}
	return ip, rec.Request.URI, rec.Size, true
}

func extractHeaderIP(headers map[string][]string) string {
	if len(headers) == 0 {
		return ""
	}
	lookupAll := func(want string) []string {
		var out []string
		for k, vals := range headers {
			if strings.EqualFold(k, want) && len(vals) > 0 {
				out = append(out, vals...)
			}
		}
		return out
	}
	for _, cf := range lookupAll("CF-Connecting-IP") {
		if ip := cleanIPString(cf); ip != "" {
			return ip
		}
	}
	for _, xff := range lookupAll("X-Forwarded-For") {
		for _, part := range strings.Split(xff, ",") {
			if ip := cleanIPString(part); ip != "" {
				return ip
			}
		}
	}
	for _, xri := range lookupAll("X-Real-IP") {
		if ip := cleanIPString(xri); ip != "" {
			return ip
		}
	}
	return ""
}

func parseNginxCombinedLogLine(line string) (string, string, int64, bool) {
	// Format: <ip> <ident> <user> [<time>] "<method> <path> <proto>" <status> <bytes> ...
	sp := strings.IndexByte(line, ' ')
	if sp <= 0 {
		return "", "", 0, false
	}
	ip := cleanIPString(strings.TrimRight(line[:sp], ","))
	if ip == "" {
		return "", "", 0, false
	}

	q1 := strings.IndexByte(line[sp:], '"')
	if q1 < 0 {
		return "", "", 0, false
	}
	reqStart := sp + q1 + 1
	q2 := strings.IndexByte(line[reqStart:], '"')
	if q2 < 0 {
		return "", "", 0, false
	}
	reqLine := line[reqStart : reqStart+q2]
	rest := strings.TrimSpace(line[reqStart+q2+1:])
	restFields := strings.Fields(rest)
	if len(restFields) < 2 {
		return "", "", 0, false
	}
	// restFields[0] is HTTP status code (100..599), restFields[1] is body_bytes_sent.
	statusCode, statusErr := strconv.Atoi(restFields[0])
	if statusErr != nil || statusCode < 100 || statusCode > 599 {
		return "", "", 0, false
	}
	if restFields[1] == "-" {
		return "", "", 0, false
	}
	bytesSent, err := strconv.ParseInt(restFields[1], 10, 64)
	if err != nil || bytesSent <= 0 {
		return "", "", 0, false
	}

	reqPath := "/"
	reqParts := strings.Fields(reqLine)
	if len(reqParts) >= 2 {
		reqPath = reqParts[1]
	}
	return ip, reqPath, bytesSent, true
}

func cleanIPString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "-" {
		return ""
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		s = host
	}
	s = strings.Trim(s, "[]")
	if parsed := net.ParseIP(s); parsed != nil {
		return parsed.String()
	}
	return ""
}

// NormalizeLogPath sanitizes request paths so subscription tokens and long queries
// never leak into storage or explode key cardinality.
func NormalizeLogPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "/"
	}
	if idx := strings.IndexAny(p, "?#"); idx >= 0 {
		p = p[:idx]
	}
	if p == "" {
		return "/"
	}
	if strings.HasPrefix(p, "/sub/") {
		return "/sub"
	}
	if strings.HasPrefix(p, "/assets/") {
		return "/assets/*"
	}
	// Collapse beyond 3 segments to keep path keys compact.
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) > 3 {
		p = "/" + strings.Join(parts[:3], "/") + "/..."
	}
	runes := []rune(p)
	if len(runes) > 64 {
		p = string(runes[:64])
	}
	return p
}
