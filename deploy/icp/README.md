# ICP 备案展示页

用于个人网站 ICP 备案的纯静态页面，同时作为 www / 根域名的 HTTPS 入口；`dns.122520.xyz` 继续由 AdGuard Home 提供 DoH/DoT。

## 拓扑

```text
80/tcp  nginx ──> 127.0.0.1:1080  BusyBox 备案页
443/tcp nginx ──┬─ Host www.122520.xyz / 122520.xyz ──> 127.0.0.1:4433  备案页 HTTPS
                └─ 其他 Host（dns.122520.xyz 等）    ──> 127.0.0.1:8443  AdGuard Home HTTPS/DoH
853/tcp AdGuard Home DoT（直连，不经 nginx）
```

- 备案页使用 1080（HTTP）和 4433（HTTPS）两个本机后端端口，公网由 nginx 按 Host 转发。
- `dns.122520.xyz` 保持 **DNS only**（不能开 Cloudflare 代理，否则 DoT 853/53 无法访问）。
- `www` 与根域名当前设置为 **DNS only**，直接访问服务器 nginx；如果重新开启 Cloudflare 代理，需要额外处理 Cloudflare 的回源 Host/Origin 规则。
- nginx 443 使用包含 `dns.122520.xyz`、`www.122520.xyz`、`122520.xyz` 的多域名 SAN 证书；AdGuard Home 的 HTTPS 移到本机 8443，不允许公网直连。

## 文件

- `index.html`：单文件静态页，无外部资源、无 JavaScript、无登录/交互。
- `icp-page.service`：BusyBox httpd，监听 `127.0.0.1:1080`。
- `nginx-icp.conf`：nginx 80/443 入口配置，443 按 Host 分流。
- `install-icp-page.sh`：安装页面、服务并替换 nginx 配置（会先备份原 `/etc/nginx/nginx.conf`）。

## 证书

nginx 443 需要 `/etc/nginx/certs/fullchain.pem` 与 `privkey.pem`，SAN 必须包含：

```text
dns.122520.xyz
www.122520.xyz
122520.xyz
```

使用 acme.sh（Cloudflare DNS-01）：

```bash
export CF_Token='<Zone.DNS Edit Token>'
~/.acme.sh/acme.sh --issue --dns dns_cf \
  -d dns.122520.xyz -d www.122520.xyz -d 122520.xyz \
  --keylength ec-384

~/.acme.sh/acme.sh --install-cert -d dns.122520.xyz --ecc \
  --key-file /etc/nginx/certs/privkey.pem \
  --fullchain-file /etc/nginx/certs/fullchain.pem \
  --reloadcmd "/usr/bin/install -m 0600 /etc/nginx/certs/privkey.pem /opt/AdGuardHome/certs/privkey.pem && /usr/bin/install -m 0644 /etc/nginx/certs/fullchain.pem /opt/AdGuardHome/certs/fullchain.pem && systemctl restart AdGuardHome.service && systemctl reload nginx.service"
```

注意：acme.sh 内部有同名 `install` shell 函数，reloadcmd 中必须使用 `/usr/bin/install` 绝对路径，否则自动续期时会出现 `cp: cannot stat 'acme.sh'`。

## 修改占位信息

打开 `index.html`，搜索 `请填写` 替换为真实备案主体、联系邮箱和联系地址：

- 备案主体名称；
- 联系邮箱、联系地址；
- 备案号已设置为 `鄂ICP备2026076545号`，并链接到 `https://beian.miit.gov.cn/`。

## 部署

```bash
sudo bash deploy/icp/install-icp-page.sh
```

前提：

1. nginx 已安装（`apt-get install -y nginx`；本配置不需要 stream 模块，但保留 `modules-enabled` 兼容）；
2. AdGuard Home 已安装，且 `tls.port_https` 已从 443 改为 `8443`；
3. 证书已放到 `/etc/nginx/certs/`。

## 校验

```bash
curl -I http://127.0.0.1/
curl --resolve www.122520.xyz:443:127.0.0.1 https://www.122520.xyz/
curl --resolve dns.122520.xyz:443:127.0.0.1 https://dns.122520.xyz/dns-query?dns=...
openssl s_client -connect 127.0.0.1:853 -servername dns.122520.xyz
```

> 国内服务器在备案完成前，运营商可能对域名 80/443 做拦截；备案完成后如仍异常，请检查云安全组 80/443/853 是否放行。

## 回滚

```bash
cp -a /etc/nginx/nginx.conf.bak.YYYYMMDD-HHMMSS /etc/nginx/nginx.conf
# 将 /opt/AdGuardHome/AdGuardHome.yaml 的 tls.port_https 改回 443
# 将 icp-page.service 改回 80，然后：
systemctl daemon-reload
systemctl restart AdGuardHome icp-page nginx
```
