// Package netredirect manages a dedicated nftables table that redirects DNS
// traffic arriving on the standard port (53) to the mosdns listener port. It is
// used by the settings page for hosts where 53 is occupied by another resolver
// (for example Clash) and mosdns listens on a custom port.
package netredirect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"
)

const (
	TableName  = "mosdns_redirect"
	sourcePort = 53
)

type Manager struct {
	logger  *slog.Logger
	nftPath string
}

func New(logger *slog.Logger) *Manager {
	path, _ := exec.LookPath("nft")
	return &Manager{logger: logger, nftPath: path}
}

func (m *Manager) Available() bool { return m.nftPath != "" }

// Enabled reports whether the managed redirect table currently exists.
func (m *Manager) Enabled(ctx context.Context) (bool, error) {
	if !m.Available() {
		return false, errors.New("nftables 命令 nft 未安装")
	}
	cmd := exec.CommandContext(ctx, m.nftPath, "list", "table", "inet", TableName)
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}

// Apply installs or removes the redirect table. When listenPort equals 53 the
// redirect is unnecessary and the table is removed.
func (m *Manager) Apply(ctx context.Context, enabled bool, listenPort int) error {
	if !m.Available() {
		if enabled {
			return errors.New("nftables 命令 nft 未安装，无法启用 53 端口重定向")
		}
		return nil
	}
	if enabled && (listenPort < 1 || listenPort > 65535 || listenPort == sourcePort) {
		enabled = false
	}
	// Remove any previous version first; missing table is not an error.
	_ = m.run(ctx, []string{"delete", "table", "inet", TableName}, nil)
	if !enabled {
		return nil
	}
	script := BuildScript(sourcePort, listenPort)
	return m.run(ctx, []string{"-f", "-"}, []byte(script))
}

func (m *Manager) run(ctx context.Context, args []string, stdin []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, m.nftPath, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("nftables 操作失败: %s", message)
	}
	return nil
}

// BuildScript returns the nftables script for redirecting UDP/TCP DNS traffic.
func BuildScript(fromPort, toPort int) string {
	return fmt.Sprintf(`table inet %s {
  chain prerouting {
    type nat hook prerouting priority dstnat; policy accept;
    udp dport %d redirect to :%d
    tcp dport %d redirect to :%d
  }
}
`, TableName, fromPort, toPort, fromPort, toPort)
}
