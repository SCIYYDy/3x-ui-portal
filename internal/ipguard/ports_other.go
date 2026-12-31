//go:build !linux

package ipguard

import (
	"errors"
	"runtime"
)

func readLocalListeningTCPPorts() (map[int]bool, error) {
	return nil, errors.New("当前系统不支持读取 /proc/net/tcp 监听端口（" + runtime.GOOS + "）")
}
