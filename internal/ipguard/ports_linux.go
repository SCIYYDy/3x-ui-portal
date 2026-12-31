//go:build linux

package ipguard

import (
	"errors"
	"fmt"
	"os"
)

func readLocalListeningTCPPorts() (map[int]bool, error) {
	out := make(map[int]bool)

	f4, err := os.Open("/proc/net/tcp")
	if err != nil {
		return nil, fmt.Errorf("无法读取 /proc/net/tcp：%w", err)
	}
	ports4 := ParseProcNetTCPListeningPorts(f4)
	_ = f4.Close()
	for p := range ports4 {
		out[p] = true
	}

	f6, err := os.Open("/proc/net/tcp6")
	if err != nil {
		// IPv6 may be disabled in kernel; tolerate ENOENT only, fail closed on permission/IO errors.
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("无法读取 /proc/net/tcp6：%w", err)
		}
		return out, nil
	}
	ports6 := ParseProcNetTCPListeningPorts(f6)
	_ = f6.Close()
	for p := range ports6 {
		out[p] = true
	}
	return out, nil
}
