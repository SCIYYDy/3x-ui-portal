package ipguard

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

// ParseProcNetTCPListeningPorts parses Linux /proc/net/tcp or /proc/net/tcp6 content
// and returns all local TCP ports currently in TCP_LISTEN state (0A).
func ParseProcNetTCPListeningPorts(r io.Reader) map[int]bool {
	ports := make(map[int]bool)
	sc := bufio.NewScanner(r)
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if first {
			first = false
			continue
		}
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		// Columns: sl local_address rem_address st ...
		if len(fields) < 4 {
			continue
		}
		// 0A == TCP_LISTEN
		if !strings.EqualFold(fields[3], "0A") {
			continue
		}
		colon := strings.LastIndexByte(fields[1], ':')
		if colon < 0 || colon+1 >= len(fields[1]) {
			continue
		}
		portHex := fields[1][colon+1:]
		p, err := strconv.ParseInt(portHex, 16, 32)
		if err != nil || p < 1 || p > 65535 {
			continue
		}
		ports[int(p)] = true
	}
	return ports
}
