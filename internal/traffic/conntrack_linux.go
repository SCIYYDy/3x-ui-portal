//go:build linux

package traffic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const conntrackAcctSysctlPath = "/proc/sys/net/netfilter/nf_conntrack_acct"

type conntrackRunner struct {
	mode          string
	agg           *BucketAggregator
	isInboundPort func(port int) bool
	logger        *slog.Logger

	mu     sync.RWMutex
	active bool
	status string
}

func newConntrackRunner(mode string, agg *BucketAggregator, isInboundPort func(port int) bool, logger *slog.Logger) *conntrackRunner {
	if logger == nil {
		logger = slog.Default()
	}
	return &conntrackRunner{
		mode:          strings.ToLower(strings.TrimSpace(mode)),
		agg:           agg,
		isInboundPort: isInboundPort,
		logger:        logger,
		status:        "尚未启动",
	}
}

func (c *conntrackRunner) Status() (bool, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.active, c.status
}

func (c *conntrackRunner) setStatus(active bool, status string) {
	c.mu.Lock()
	c.active = active
	c.status = status
	c.mu.Unlock()
}

func (c *conntrackRunner) Start(ctx context.Context) {
	if c.mode == "off" {
		c.setStatus(false, "已通过 PORTAL_CONNTRACK_MODE=off 关闭")
		return
	}

	// Pre-flight 1: verify nf_conntrack_acct == 1
	acctRaw, err := os.ReadFile(conntrackAcctSysctlPath)
	if err != nil {
		c.setStatus(false, "宿主机未启用 nf_conntrack 或无法读取 nf_conntrack_acct（已优雅降级为 L1+L2）")
		return
	}
	if strings.TrimSpace(string(acctRaw)) != "1" {
		c.setStatus(false, "宿主机 nf_conntrack_acct=0（执行 sysctl -w net.netfilter.nf_conntrack_acct=1 可开启 L3 连接记账）")
		return
	}

	// Pre-flight 2: open pure-Go AF_NETLINK / NETLINK_NETFILTER socket (requires CAP_NET_ADMIN)
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_NETFILTER)
	if err != nil {
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			c.setStatus(false, "缺少 CAP_NET_ADMIN 权限，无法订阅内核 nf_conntrack（已优雅降级为 L1+L2）")
			return
		}
		c.setStatus(false, fmt.Sprintf("创建 Netlink socket 失败：%v（已优雅降级为 L1+L2）", err))
		return
	}

	sa := &unix.SockaddrNetlink{
		Family: unix.AF_NETLINK,
	}
	if err := unix.Bind(fd, sa); err != nil {
		_ = unix.Close(fd)
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			c.setStatus(false, "缺少 CAP_NET_ADMIN 权限，无法绑定 Netlink（已优雅降级为 L1+L2）")
			return
		}
		c.setStatus(false, fmt.Sprintf("绑定 Netlink 失败：%v（已优雅降级为 L1+L2）", err))
		return
	}

	if err := unix.SetsockoptInt(fd, unix.SOL_NETLINK, unix.NETLINK_ADD_MEMBERSHIP, unix.NFNLGRP_CONNTRACK_DESTROY); err != nil {
		_ = unix.Close(fd)
		if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
			c.setStatus(false, "缺少 CAP_NET_ADMIN 权限，无法订阅 NFNLGRP_CONNTRACK_DESTROY（已优雅降级为 L1+L2）")
			return
		}
		c.setStatus(false, fmt.Sprintf("订阅 nf_conntrack 事件失败：%v（已优雅降级为 L1+L2）", err))
		return
	}

	// Best-effort receive buffer size & 1s read timeout for clean context cancellation.
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUF, 1<<20)
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 1, Usec: 0})

	c.setStatus(true, "已启用 Linux nf_conntrack 连接销毁记账（零逐包抓包）")
	go c.readLoop(ctx, fd)
}

func (c *conntrackRunner) readLoop(ctx context.Context, fd int) {
	defer func() {
		_ = unix.Close(fd)
		c.setStatus(false, "已停止")
	}()

	buf := make([]byte, 64*1024)
	for {
		if ctx.Err() != nil {
			return
		}
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.ENOBUFS) {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			c.logger.Warn("nf_conntrack netlink recv stopped", "error", err)
			return
		}
		if n <= 0 {
			continue
		}

		events, _ := DecodeConntrackDestroyMessages(buf[:n])
		if len(events) == 0 {
			continue
		}
		now := time.Now().UTC()
		for _, ev := range events {
			c.recordEvent(ev, now)
		}
	}
}

func (c *conntrackRunner) recordEvent(ev ConntrackEvent, now time.Time) {
	RecordConntrackEvent(c.agg, ev, c.isInboundPort, now)
}
