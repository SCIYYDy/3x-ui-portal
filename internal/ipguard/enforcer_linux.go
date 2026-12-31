//go:build linux

package ipguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const nftCommandTimeout = 5 * time.Second

// NFTEnforcer manages ONLY table inet portal_ip_guard via non-shell `nft` invocations.
// Works as non-root UID 10001 when CAP_NET_ADMIN is inherited via ambient capabilities.
type NFTEnforcer struct {
	nftBin string
}

func NewDefaultEnforcer(nftBin string) Enforcer {
	bin := strings.TrimSpace(nftBin)
	if bin == "" {
		bin = "nft"
	}
	return &NFTEnforcer{nftBin: bin}
}

func (e *NFTEnforcer) Name() string {
	return "nftables"
}

func (e *NFTEnforcer) Probe(ctx context.Context) error {
	if _, err := exec.LookPath(e.nftBin); err != nil {
		return fmt.Errorf("未找到 nft 命令（%s），请安装 nftables 工具包", e.nftBin)
	}
	_, stderr, err := e.runNft(ctx, "", "-j", "list", "tables")
	if err != nil {
		return classifyNftError("检查 nftables 权限失败", err, stderr)
	}
	return nil
}

func (e *NFTEnforcer) Sync(ctx context.Context, targetPorts []int, bans []DesiredBan, now time.Time) error {
	if _, err := exec.LookPath(e.nftBin); err != nil {
		return fmt.Errorf("未找到 nft 命令（%s），无法同步防火墙规则", e.nftBin)
	}
	script, err := RenderNftRuleset(targetPorts, bans, now)
	if err != nil {
		return err
	}
	_, stderr, err := e.runNft(ctx, script, "-f", "-")
	if err != nil {
		return classifyNftError("写入 nftables 专表失败", err, stderr)
	}
	return nil
}

func (e *NFTEnforcer) ReadState(ctx context.Context) (KernelState, error) {
	if _, err := exec.LookPath(e.nftBin); err != nil {
		return KernelState{BlockedIPs: make(map[string]bool)}, fmt.Errorf("未找到 nft 命令（%s）", e.nftBin)
	}
	stdout, stderr, err := e.runNft(ctx, "", "-j", "list", "table", TableFamily, TableName)
	if err != nil {
		lower := strings.ToLower(stderr)
		if strings.Contains(lower, "no such file or directory") || strings.Contains(lower, "does not exist") {
			return KernelState{
				TablePresent: false,
				BlockedIPs:   make(map[string]bool),
			}, nil
		}
		return KernelState{BlockedIPs: make(map[string]bool)}, classifyNftError("读取 nftables 专表失败", err, stderr)
	}
	return ParseNftTableJSON(stdout)
}

func (e *NFTEnforcer) runNft(ctx context.Context, stdin string, args ...string) ([]byte, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, nftCommandTimeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, e.nftBin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.Bytes(), strings.TrimSpace(errBuf.String()), err
}

func classifyNftError(action string, err error, stderr string) error {
	lower := strings.ToLower(stderr)
	if strings.Contains(lower, "operation not permitted") || strings.Contains(lower, "permission denied") {
		return fmt.Errorf("%s：缺少 CAP_NET_ADMIN 权限（%s）", action, stderr)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%s：未找到 nft 可执行文件", action)
	}
	if stderr != "" {
		return fmt.Errorf("%s：%s", action, stderr)
	}
	return fmt.Errorf("%s：%v", action, err)
}
