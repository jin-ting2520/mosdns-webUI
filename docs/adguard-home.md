# AdGuard Home 前置 + DoH/DoT + ACME（可选）

本项目的二进制默认让 mosdns 监听 `5335`，由 AdGuard Home 在 `53` 提供局域网/公网 DNS，
再把上游指回 mosdns；AdGuard 同时负责 DoH/DoT 和查询统计。

如果还需要备案展示页，建议在 AdGuard 前加一层 nginx：

```text
80   nginx -> 127.0.0.1:1080  ICP 备案页（BusyBox）
443  nginx:
       Host www / 根域名 -> 127.0.0.1:4433  ICP 备案页 HTTPS
       其他 Host（含 dns） -> 127.0.0.1:8443  AdGuard Home HTTPS/DoH
853  AdGuard Home DoT（直连）
53   AdGuard Home DNS
```

备案页与 nginx 配置见 [deploy/icp/README.md](../deploy/icp/README.md)。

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

### 与 ShellCrash 共存

ShellCrash 的 `firewall_area=3`、`dns_mod=mix` 时，会通过 nftables 把来自
`172.16.0.0/16`、`172.18.0.0-172.20.255.255` 以及本机 `127.0.0.0/8` 的 53 端口查询
重定向到 ShellCrash 的 `5353`。因此：

- 局域网 / Docker / 本机查询会被 ShellCrash DNS 接管，不会到达 AdGuard 的 53；
- 公网来源访问 AdGuard 53 不受影响；
- AdGuard 的 DoH 443、DoT 853 直连，不经过 ShellCrash 的 53 重定向。

如果希望 AdGuard 接管局域网 53，需要调整 ShellCrash 的 `firewall_area` / LAN 代理模式，
但这会影响 fake-ip 与透明代理，需先评估。

## 3. DoH / DoT

AdGuard Home 的 TLS 设置（HTTPS 只监听本机 8443，由 nginx 443 对外分流）：

```yaml
tls:
  enabled: true
  server_name: "dns.example.com"
  port_https: 8443
  port_dns_over_tls: 853
  certificate_path: "/opt/AdGuardHome/certs/fullchain.pem"
  private_key_path: "/opt/AdGuardHome/certs/privkey.pem"
```

客户端地址：

- DoH：`https://dns.example.com/dns-query`
- DoT：`tls://dns.example.com:853`

DoH 使用 RFC 8484（`application/dns-message`），AdGuard 不提供 `/dns-query?name=...` 的 JSON API。

## 4. ACME 证书（Cloudflare DNS-01）

如果域名权威 DNS 在 Cloudflare，推荐使用 acme.sh 的 DNS-01，不依赖 80/443 验证。
需要为 `dns`、`www` 和根域名一起签发 SAN 证书：

```bash
curl https://get.acme.sh | sh -s -m admin@example.com
export CF_Token='<Zone.DNS Edit Token>'
~/.acme.sh/acme.sh --issue --dns dns_cf \
  -d dns.example.com -d www.example.com -d example.com \
  --keylength ec-384
mkdir -p /etc/nginx/certs
~/.acme.sh/acme.sh --install-cert -d dns.example.com --ecc \
  --key-file /etc/nginx/certs/privkey.pem \
  --fullchain-file /etc/nginx/certs/fullchain.pem \
  --reloadcmd "/usr/bin/install -m 0600 /etc/nginx/certs/privkey.pem /opt/AdGuardHome/certs/privkey.pem && /usr/bin/install -m 0644 /etc/nginx/certs/fullchain.pem /opt/AdGuardHome/certs/fullchain.pem && systemctl restart AdGuardHome.service && systemctl reload nginx.service"
```

注意：

- reloadcmd 中必须使用 `/usr/bin/install` 绝对路径。acme.sh 内部定义了同名 `install` 函数，直接写 `install` 会触发 acme.sh 自安装并导致续期失败。
- acme.sh 会写入 root 的 cron 自动续期；`CF_Token` 保存在 `/root/.acme.sh/account.conf`（600）。
- 如果域名 NS 是 Cloudflare，阿里云 DNS 的 `Ali_Key/Ali_Secret` 无法完成 DNS-01。

## 5. 端口

至少需要放行：

- `53/tcp`、`53/udp`：AdGuard DNS
- `80/tcp`：备案页 HTTP
- `443/tcp`：nginx（备案页 HTTPS + DoH 反代）
- `853/tcp`：AdGuard DoT
- `3000/tcp`：AdGuard 管理页 HTTP（可选，建议只对内网开放）
- `8080/tcp`：mosdns-webUI controller

仅本机监听：`1080/tcp`（备案页 HTTP 后端）、`4433/tcp`（备案页 HTTPS 后端）、`8443/tcp`（AdGuard HTTPS/DoH 后端）。
