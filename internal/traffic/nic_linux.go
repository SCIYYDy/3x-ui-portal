//go:build linux

package traffic

import (
	"os"
	"strings"
)

func readProcNetDevFallback() (rxBytes, txBytes int64, source string, ok bool) {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0, NICSourceUnavail, false
	}
	inContainer := detectLinuxContainer()
	rx, tx, parsed := parseProcNetDev(string(raw), inContainer)
	if !parsed {
		return 0, 0, NICSourceUnavail, false
	}
	return rx, tx, NICSourceProcDev, true
}

func detectLinuxContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if b, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		s := strings.ToLower(string(b))
		if strings.Contains(s, "docker") || strings.Contains(s, "containerd") || strings.Contains(s, "kubepods") || strings.Contains(s, "podman") {
			return true
		}
	}
	return false
}
