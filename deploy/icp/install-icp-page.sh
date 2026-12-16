#!/usr/bin/env bash
# 安装备案展示页 + Nginx 入口分流。
# 拓扑：
#   80   nginx -> 127.0.0.1:1080 (BusyBox 备案页)
#   443  nginx:
#          Host www.122520.xyz / 122520.xyz -> 127.0.0.1:4433 (备案页 HTTPS)
#          其他 Host (含 dns.122520.xyz)   -> 127.0.0.1:8443 (AdGuard HTTPS/DoH)
#   853  AdGuard DoT（直连，不经 nginx）
set -euo pipefail

if [[ ${EUID} -ne 0 ]]; then
  echo "请使用 root 运行：sudo bash deploy/icp/install-icp-page.sh" >&2
  exit 1
fi

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
src_dir="${root}/deploy/icp"
dst_dir="/var/www/icp"
cert_dir="/etc/nginx/certs"

if ! command -v nginx >/dev/null 2>&1; then
  echo "未安装 nginx，请先执行：apt-get update && apt-get install -y nginx" >&2
  exit 1
fi
if ! command -v busybox >/dev/null 2>&1; then
  echo "缺少 busybox，请先安装：apt-get install -y busybox" >&2
  exit 1
fi
if [[ ! -s "${cert_dir}/fullchain.pem" || ! -s "${cert_dir}/privkey.pem" ]]; then
  echo "缺少 TLS 证书 ${cert_dir}/fullchain.pem 或 privkey.pem。" >&2
  echo "请先按 docs/adguard-home.md 用 acme.sh 签发包含 dns/www/apex 的 SAN 证书并 install-cert 到 ${cert_dir}。" >&2
  echo "同时请确认 AdGuard Home 的 tls.port_https 已改为 8443（443 由 nginx 接管）。" >&2
  exit 1
fi

install -d -m 0755 "${dst_dir}"
install -m 0644 "${src_dir}/index.html" "${dst_dir}/index.html"
install -m 0644 "${src_dir}/icp-page.service" /etc/systemd/system/icp-page.service

if [[ -f /etc/nginx/nginx.conf ]]; then
  cp -a /etc/nginx/nginx.conf "/etc/nginx/nginx.conf.bak.$(date +%Y%m%d-%H%M%S)"
fi
install -m 0644 "${src_dir}/nginx-icp.conf" /etc/nginx/nginx.conf

nginx -t
systemctl daemon-reload
systemctl enable --now icp-page.service nginx.service
systemctl restart icp-page.service
systemctl restart nginx.service
sleep 1

curl -fsS -o /dev/null -w '  http://127.0.0.1/ -> HTTP %{http_code}\n' http://127.0.0.1/ || {
  echo "Nginx HTTP 检查失败，请查看：systemctl status nginx icp-page --no-pager" >&2
  exit 1
}
echo "已安装备案页与 Nginx 分流。"
echo "请确认 AdGuard Home 的 tls.port_https=8443，且 DoH 仍可通过 443 访问。"
