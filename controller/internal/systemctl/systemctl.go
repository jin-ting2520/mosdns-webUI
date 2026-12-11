// Package systemctl runs a small allow-listed set of systemd operations for the
// controller. In binary deployments a polkit rule grants the controller user
// permission to manage mosdns.service; container deployments return an error
// because the mosdns container is not a systemd unit.
package systemctl

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const MosdnsUnit = "mosdns.service"

type Manager struct {
	binary string
}

func New() *Manager {
	path, _ := exec.LookPath("systemctl")
	return &Manager{binary: path}
}

func (m *Manager) Available() bool { return m.binary != "" }

// Restart restarts mosdns.service. It blocks until systemctl returns; the
// service itself may still be starting when the call returns.
func (m *Manager) Restart(ctx context.Context) error {
	if !m.Available() {
		return errors.New("当前环境没有 systemctl，无法重启 mosdns（容器部署请重启 mosdns 容器）")
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, m.binary, "restart", MosdnsUnit)
	output, err := cmd.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("systemctl restart %s 失败: %s", MosdnsUnit, message)
	}
	return nil
}
