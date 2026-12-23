#!/usr/bin/env bash
set -euo pipefail

if [[ ${EUID} -ne 0 ]]; then
  printf '%s\n' 'Run this installer with sudo.' >&2
  exit 1
fi

package_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

getent group mosdns-manager >/dev/null || groupadd --system mosdns-manager
id -u mosdns >/dev/null 2>&1 || useradd --system --gid mosdns-manager --home-dir /var/lib/mosdns --shell /usr/sbin/nologin mosdns
id -u mosdns-controller >/dev/null 2>&1 || useradd --system --gid mosdns-manager --home-dir /var/lib/mosdns-controller --shell /usr/sbin/nologin mosdns-controller

# The mosdns service owns its managed config file (hot reload writes it), so the
# directory is group-writable for the shared mosdns-manager group.
install -d -o root -g mosdns-manager -m 0770 /etc/mosdns-manager /etc/mosdns-manager/mosdns /etc/mosdns-manager/mosdns/rules
install -d -o mosdns -g mosdns-manager -m 0750 /var/lib/mosdns
install -d -o mosdns-controller -g mosdns-manager -m 0750 /var/lib/mosdns-controller
install -m 0755 "${package_dir}/bin/mosdns" /usr/local/bin/mosdns
install -m 0755 "${package_dir}/bin/controller" /usr/local/bin/controller
# 保留已有 mosdns 配置（监听端口、规则、IP 优选 black_hole 等由 WebUI 管理）；仅首次安装写入模板，升级时写 .new 供人工参考。
if [[ ! -f /etc/mosdns-manager/mosdns/config.yaml ]]; then
  install -o root -g mosdns-manager -m 0660 "${package_dir}/etc/mosdns/config.yaml" /etc/mosdns-manager/mosdns/config.yaml
else
install -o root -g mosdns-manager -m 0640 "${package_dir}/etc/mosdns/config.yaml" /etc/mosdns-manager/mosdns/config.yaml.new
fi
# 保留已有 controller 配置（含 web.base_path、监听地址等站点定制）；升级时写 .new。
if [[ ! -f /etc/mosdns-manager/controller.yaml ]]; then
  install -o root -g mosdns-manager -m 0640 "${package_dir}/etc/controller/config.yaml" /etc/mosdns-manager/controller.yaml
else
  install -o root -g mosdns-manager -m 0640 "${package_dir}/etc/controller/config.yaml" /etc/mosdns-manager/controller.yaml.new
fi
install -m 0644 "${package_dir}/systemd/mosdns.service" /etc/systemd/system/mosdns.service
install -m 0644 "${package_dir}/systemd/mosdns-controller.service" /etc/systemd/system/mosdns-controller.service
# Allow the controller user to restart only mosdns.service (WebUI restart button).
if [[ -f "${package_dir}/polkit/50-mosdns-controller.rules" ]]; then
  install -d -m 0755 /etc/polkit-1/rules.d
  install -m 0644 "${package_dir}/polkit/50-mosdns-controller.rules" /etc/polkit-1/rules.d/50-mosdns-controller.rules
  systemctl try-reload-or-restart polkit 2>/dev/null || true
fi

if [[ ! -f /etc/mosdns-manager/mosdns_control_token ]]; then
  umask 077
  openssl rand -hex 32 > /etc/mosdns-manager/mosdns_control_token
fi
chown root:mosdns-manager /etc/mosdns-manager/mosdns_control_token
chmod 0440 /etc/mosdns-manager/mosdns_control_token

systemctl daemon-reload
systemctl enable mosdns.service mosdns-controller.service
printf '%s\n' 'Installed. Default upstreams: AliDNS DoH (default), domestic and oversea groups. Start both services.'
