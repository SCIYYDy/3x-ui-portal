package traffic

import (
	"strconv"
	"strings"
)

// parseProcNetDev parses Linux /proc/net/dev content and sums rx/tx bytes across non-virtual host NICs.
// When inContainer is true and no host bridge/veth interfaces are visible (typical Docker bridge isolation),
// it reports ok=false so the collector honestly reports NIC source as "unavailable".
func parseProcNetDev(content string, inContainer bool) (rxBytes, txBytes int64, ok bool) {
	lines := strings.Split(content, "\n")
	var totalRx, totalTx int64
	var countedIfaces int
	var hasHostNetHint bool

	type ifaceStat struct {
		name string
		rx   int64
		tx   int64
	}
	var stats []ifaceStat

	for _, raw := range lines {
		colon := strings.IndexByte(raw, ':')
		if colon < 0 {
			continue
		}
		name := strings.TrimSpace(raw[:colon])
		fields := strings.Fields(raw[colon+1:])
		if len(fields) < 9 {
			continue
		}
		rxU, err1 := strconv.ParseUint(fields[0], 10, 64)
		txU, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		rx := clampUint64ToInt64(rxU)
		tx := clampUint64ToInt64(txU)
		if name == "docker0" || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") {
			hasHostNetHint = true
		}
		stats = append(stats, ifaceStat{name: name, rx: rx, tx: tx})
	}

	if inContainer && !hasHostNetHint {
		// Default Docker bridge netns only sees lo + container eth0, not host NIC.
		return 0, 0, false
	}

	for _, st := range stats {
		if isVirtualOrLoopbackIface(st.name) {
			continue
		}
		if st.rx > 0 {
			totalRx += st.rx
		}
		if st.tx > 0 {
			totalTx += st.tx
		}
		countedIfaces++
	}
	if countedIfaces == 0 {
		return 0, 0, false
	}
	return totalRx, totalTx, true
}

func isVirtualOrLoopbackIface(name string) bool {
	if name == "" || name == "lo" {
		return true
	}
	for _, prefix := range []string{
		"docker", "veth", "br-", "virbr", "cni", "flannel", "cali", "kube", "tun", "tap",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
