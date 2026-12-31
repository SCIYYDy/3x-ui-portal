//go:build linux

package ipguard

import "os"

func readLocalListeningTCPPorts() map[int]bool {
	out := make(map[int]bool)
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		ports := ParseProcNetTCPListeningPorts(f)
		_ = f.Close()
		for p := range ports {
			out[p] = true
		}
	}
	return out
}
