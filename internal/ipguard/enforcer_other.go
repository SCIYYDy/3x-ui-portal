//go:build !linux

package ipguard

import (
	"context"
	"errors"
	"runtime"
	"time"
)

type unsupportedEnforcer struct{}

func NewDefaultEnforcer(string) Enforcer {
	return &unsupportedEnforcer{}
}

func (e *unsupportedEnforcer) Name() string {
	return "unsupported (" + runtime.GOOS + ")"
}

func (e *unsupportedEnforcer) Probe(context.Context) error {
	return errors.New("仅 Linux 宿主机支持 nftables 内核封禁（当前系统：" + runtime.GOOS + "）")
}

func (e *unsupportedEnforcer) Sync(context.Context, []int, []DesiredBan, time.Time) error {
	return errors.New("仅 Linux 宿主机支持 nftables 内核封禁（当前系统：" + runtime.GOOS + "）")
}

func (e *unsupportedEnforcer) ReadState(context.Context) (KernelState, error) {
	return KernelState{BlockedIPs: make(map[string]bool)}, errors.New("仅 Linux 宿主机支持 nftables 内核封禁（当前系统：" + runtime.GOOS + "）")
}
