# mosdns-webui

基于 [LuoYe](https://github.com/luoye663) 原项目持续增强的 DNS Web 管理平台，内置 vendored `mosdns`（v5 插件体系），提供动态规则、上游组、查询分析、GeoData、优选 IP、配置中心等能力。

> [!NOTE]
> 本项目功能需要从源码构建，原项目 Releases / Docker 镜像不包含这些改动。
> 贡献者与上游归属见 [CONTRIBUTORS.md](CONTRIBUTORS.md)。

## 功能概览

- **规则与订阅**：白名单、黑名单、自定义解析、不记录、路由；支持文本、hosts、Adblock、V2Ray `geosite.dat`（仅用于路由订阅）；规则版本保留最近 10 条，支持回滚与订阅源热刷新。
- **上游 DNS**：多上游组（竞速 / 加权 / 主备），组级缓存、否定缓存、ECS、引导 DNS；支持 `enable_pipeline` 管线复用探测与 `enable_http3`（DoH3/QUIC，开启前实际探测）。
- **查询与统计**：SQLite 统计与查询审计、SSE 实时查询日志（切页/标签页隐藏自动停流并批量更新）、应答 A/AAAA 详情；运行概览新增「上游 DNS 状态」（健康状态、查询数、占比、平均/峰值延时、错误率、最近成功）。
- **配置与安全**：全参数 mosdns 配置中心（schema 表单、YAML 高级模式、校验、热重载、历史回滚）；管理员 session、CSRF、内部 Bearer Token；非 root 容器与 systemd 部署。
- **网络加速与数据库**：Cloudflare 优选 IP（TCP/下载测速，支持预设/自定义测速 URL，`ip_set + black_hole` 改写）、GitHub hosts 优选；GeoIP/GeoSet 每日自动更新及镜像探测。

## 项目截图

**运行概览**

![运行概览](docs/images/overview.webp)

**上游 DNS 状态**

![上游 DNS 状态](docs/images/upstream-status.webp)

**查询日志**

![查询日志](docs/images/queries.webp)

**规则管理**

![规则管理](docs/images/rules.webp)

**上游 DNS（含 HTTP/3 开关）**

![上游 DNS](docs/images/upstreams.webp)

## 快速开始

### 环境要求

- Go 1.26+（CI 使用 `1.26.x`；模块 `go` 指令基线为 `1.25.0`）
- Node.js 22+、npm
- Linux 与 `openssl`（二进制安装脚本使用 systemd）
- Docker / Docker Compose v2（可选；宿主机生成配置需要 `envsubst`，Debian/Ubuntu 包名为 `gettext-base`）

### 方式一：二进制部署（推荐）

```bash
git clone https://github.com/jin-ting2520/mosdns-webUI.git
cd mosdns-webUI
npm --prefix web ci
make binary-package
sudo bash deploy/binary/package/install.sh
sudo systemctl start mosdns.service mosdns-controller.service
```

- 访问 `http://<部署主机IP>:8080` 初始化管理员。
- 默认 mosdns 监听 `5335/udp`、`5335/tcp`，WebUI `8080/tcp`；mosdns API `9091`、controller ingest `8081` 仅监听 `127.0.0.1`。
- 默认预置 `domestic_dns`（阿里 / DNSPod DoH）与 `oversea_dns`（Google / Quad9 / Cloudflare DoH，经本机 SOCKS5，默认组），可在「上游 DNS」页面修改并热加载。
- 如需直接监听 `53`，可在 WebUI 修改监听端口并重启 mosdns；请先停用占用 53 的服务（如 `systemd-resolved`、dnsmasq、Clash 等）。
- 数据目录：`/var/lib/mosdns`、`/var/lib/mosdns-controller`；配置：`/etc/mosdns-manager`。升级、备份与排障见 [deploy/binary/README.md](deploy/binary/README.md)、[docs/troubleshooting.md](docs/troubleshooting.md)。

### 方式二：Docker Compose（源码构建）

```bash
umask 077
mkdir -p deploy/secrets
openssl rand -hex 32 > deploy/secrets/mosdns_control_token
chmod 0444 deploy/secrets/mosdns_control_token
make configs
docker compose -f deploy/docker-compose.yml up -d --build
```

- Docker 仅映射宿主机的 `53/udp`、`53/tcp` 与 `8080/tcp`，`9091`/`8081` 仅在 Compose 内部网络开放。
- Compose 使用当前项目镜像名 `mosdns-webui`（mosdns）与 `mosdns-webui-controller`（controller），直接从当前源码构建，不依赖原项目镜像。
- 首次启动后访问 `http://<部署主机IP>:8080` 初始化管理员；发版与凭据配置见 [docs/release-configuration.md](docs/release-configuration.md)。

### 方式三：本地开发

```bash
npm --prefix web ci
make local-init
make local-up   # 或分别在两个终端执行 make local-mosdns / make local-controller
```

本地环境仅监听回环地址：DNS `5353`、WebUI `18080`、mosdns API `19091`、ingest `18081`，数据写入 `.local/`。详情见 [docs/development.md](docs/development.md)。

## 配置与运维要点

- **规则优先级**：access（白名单/黑名单）、answer（自定义解析）、logging（不记录）、route（路由）四类独立匹配，按固定流程执行；只有路由规则与路由订阅源共享唯一「执行顺序」。被拦截的查询在缓存前生效。
- **配置中心**：YAML 是启动引导配置；规则与上游组由 WebUI 热更新并持久化到 `/var/lib/mosdns/dynamic-rules.json`、上游注册表快照，不写回 YAML。监听地址变更需重启 mosdns（页面提供重启按钮）；日志文件路径切换也需重启。
- **上游 HTTP/3**：仅 `https://`（DoH）可开启 `enable_http3`。开启前 controller 使用本组引导 DNS 解析上游域名并实际发送 HTTP/3 探测，成功后才允许开启；HTTP/3 基于 UDP，不经过 SOCKS5 代理。
- **HTTP/3 使用建议**：默认保持 TCP DoH（HTTP/2）；H3 可能受 UDP QoS、丢包或运营商干扰影响，仅在探测通过且实测稳定时对直连上游开启，海外经 SOCKS5 的上游开启 H3 会绕过代理。
- **实时查询流**：离开查询页或标签页隐藏时自动断开 SSE，重新可见时恢复并批量刷新；避免长时间后台积压导致浏览器卡顿。
- **子路径部署**：controller 支持 `web.base_path`（例如 `/mosdns`）。配置后 WebUI 资源使用相对路径、路由与 API 自动带前缀，并只接受带该前缀的请求；反向代理需把 `/<前缀>` 的**原始路径**转发给 controller（如 nginx `location /mosdns { proxy_pass http://127.0.0.1:8080; proxy_buffering off; }`）。留空则保持根路径部署。
- **密钥与安全**：`deploy/secrets/mosdns_control_token`、管理员密码等不得提交到仓库；外部订阅与数据源 URL 有公网地址与端口限制（SSRF 防护）。

## 文档索引

- [二进制部署说明](deploy/binary/README.md)
- [开发说明](docs/development.md)
- [发版与发布凭据](docs/release-configuration.md)
- [故障排查](docs/troubleshooting.md)
- [集成测试](tests/integration/README.md)
- [mosdns 兼容性说明](docs/mosdns-v5.3.4-compatibility.md) · [mosdns 上游升级](mosdns/UPSTREAM.md)
- [许可证边界](docs/license-boundary.md) · [贡献者](CONTRIBUTORS.md)

## 开发与测试

```bash
make test     # Go 单元测试 + WebUI 类型检查
make build    # 构建 WebUI、mosdns、controller
make race     # dynamic_rule_engine、query_audit、controller race 检查
make lint     # go vet + WebUI 类型检查
```

CI 工作流见 [.github/workflows/ci.yml](.github/workflows/ci.yml)，覆盖 Go 测试、race 检查、WebUI 构建和多架构 Docker 构建。

## Contributors

- **LuoYe** ([@luoye663](https://github.com/luoye663))：原项目作者及基础实现。
- **jinting** ([@jin-ting2520](https://github.com/jin-ting2520))：本分支维护者，负责 GeoData、优选 IP、配置中心、查询流、上游状态、HTTP/3 探测等增强。
- **IrineSistiana** ([@IrineSistiana](https://github.com/IrineSistiana))：`mosdns` 上游作者。

完整说明见 [CONTRIBUTORS.md](CONTRIBUTORS.md)。

## 版本与许可证

- mosdns 上游基线：官方 `main` 提交 `9cfb7ce`；定制改动见 `mosdns/UPSTREAM.md` 与 `patches/mosdns/`。
- 兼容性与 GPL 边界分别见 [docs/mosdns-v5.3.4-compatibility.md](docs/mosdns-v5.3.4-compatibility.md)、[docs/license-boundary.md](docs/license-boundary.md)。
- 不得提交 token、密码、真实私有 DoH URL、生成的 secret 文件或 DNS 数据。
