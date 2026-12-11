#!/usr/bin/env bash
# 安装 ICP 备案静态展示页（BusyBox httpd，监听 80/tcp）。
set -euo pipefail

if [[ ${EUID} -ne 0 ]]; then
  echo "请使用 root 运行：sudo bash deploy/icp/install-icp-page.sh" >&2
  exit 1
fi

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
src_dir="${root}/deploy/icp"
dst_dir="/var/www/icp"

if ! command -v busybox >/dev/null 2>&1; then
  echo "缺少 busybox，请先安装：apt-get install -y busybox" >&2
  exit 1
fi

install -d -m 0755 "${dst_dir}"
install -m 0644 "${src_dir}/index.html" "${dst_dir}/index.html"
install -m 0644 "${src_dir}/icp-page.service" /etc/systemd/system/icp-page.service

systemctl daemon-reload
systemctl enable --now icp-page.service
sleep 1

echo "已安装 ICP 展示页："
curl -fsS -o /dev/null -w '  http://127.0.0.1/ -> HTTP %{http_code}\n' http://127.0.0.1/ || {
  echo "服务未通过本机 HTTP 检查，请查看：systemctl status icp-page --no-pager" >&2
  exit 1
}
echo
echo "请编辑 ${dst_dir}/index.html 替换备案主体、备案号等占位信息，然后：systemctl restart icp-page"
