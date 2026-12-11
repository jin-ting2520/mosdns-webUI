# AdGuard Home 前置 + DoH/DoT + ACME（可选）

本项目的二进制默认让 mosdns 监听 `5335`，由 AdGuard Home 在 `53` 提供局域网/公网 DNS，
再把上游指回 mosdns；AdGuard 同时负责 DoH/DoT 和查询统计。

## 1. 安装 AdGuard Home

```bash
mkdir -p /opt/AdGuardHome
# 从 https://github.com/AdguardTeam/AdGuardHome/releases 下载 linux_amd64 包
tar -xzf AdGuardHome_linux_amd64.tar.gz -C /opt/AdGuardHome --strip-components=1
/opt/AdGuardHome/AdGuardHome --version
```

首次运行后访问 `http://<服务器IP>:3000` 完成初始化，DNS 端口填 `53`。也可以直接使用
systemd 单元把工作目录固定为 `/opt/AdGuardHome`。

## 2. DNS 上游

AdGuard Home 的 DNS 设置中只保留 mosdns：

```yaml
dns:
  upstream_dns:
    - 127.0.0.1:5335
  bootstrap_dns:
    - 223.5.5.5:53
    - 119.29.29.29:53
  upstream_mode: load_balance
```

不要把 AdGuard 的上游重新指回 `127.0.0.1:53`，否则会形成 DNS 循环。

## 3. DoH / DoT

AdGuard Home 的 TLS 设置：

```yaml
tls:
  enabled: true
  server_name: "dns.example.com"
  port_https: 443
  port_dns_over_tls: 853
  certificate_path: "/opt/AdGuardHome/certs/fullchain.pem"
  private_key_path: "/opt/AdGuardHome/certs/privkey.pem"
```

客户端地址：

- DoH：`https://dns.example.com/dns-query`
- DoT：`tls://dns.example.com:853`

DoH 使用 RFC 8484（`application/dns-message`），AdGuard 不提供 `/dns-query?name=...` 的 JSON API。

## 4. ACME 证书（Cloudflare DNS-01）

如果域名权威 DNS 在 Cloudflare，推荐使用 acme.sh 的 DNS-01，不依赖 80/443 验证：

```bash
curl https://get.acme.sh | sh -s email=admin@example.com
export CF_Token='<Zone.DNS Edit Token>'
~/.acme.sh/acme.sh --issue --dns dns_cf -d dns.example.com --keylength ec-384
mkdir -p /opt/AdGuardHome/certs
~/.acme.sh/acme.sh --install-cert -d dns.example.com --ecc \
  --key-file /opt/AdGuardHome/certs/privkey.pem \
  --fullchain-file /opt/AdGuardHome/certs/fullchain.pem \
  --reloadcmd "systemctl restart AdGuardHome.service"
```

acme.sh 会写入 root 的 cron 自动续期；`CF_Token` 保存在 `/root/.acme.sh/account.conf`（600）。
如果域名 NS 是 Cloudflare，阿里云 DNS 的 `Ali_Key/Ali_Secret` 无法完成 DNS-01。

## 5. 端口

至少需要放行：

- `53/tcp`、`53/udp`：AdGuard DNS
- `443/tcp`：DoH + AdGuard 管理页 HTTPS
- `853/tcp`：DoT
- `3000/tcp`：AdGuard 管理页 HTTP（可选，建议只对内网开放）
- `8080/tcp`：mosdns-webUI controller
