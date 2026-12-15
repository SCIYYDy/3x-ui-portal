//go:build !linux

package traffic

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

type conntrackRunner struct {
	mode   string
	mu     sync.RWMutex
	active bool
	status string
}

func newConntrackRunner(mode string, _ *BucketAggregator, _ func(port int) bool, _ *slog.Logger) *conntrackRunner {
	m := strings.ToLower(strings.TrimSpace(mode))
	st := "当前非 Linux 环境，自动降级为 L1+L2"
	if m == "off" {
		st = "已通过 PORTAL_CONNTRACK_MODE=off 关闭"
	}
	return &conntrackRunner{
		mode:   m,
		active: false,
		status: st,
	}
}

func (c *conntrackRunner) Start(_ context.Context) {
	// No-op on non-Linux systems.
}

func (c *conntrackRunner) Status() (bool, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.active, c.status
}
