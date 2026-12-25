# 开发说明

## 固定基线

`mosdns/` 是随仓库分发的 vendored 源码：官方 `IrineSistiana/mosdns` `main` commit `9cfb7ce`（v5.3.4 之后）+ 本项目自定义插件。对应上游 commit 记录在 `mosdns/UPSTREAM_COMMIT`，定制改动补丁为 `patches/mosdns/0001-managed-dns-custom-features.patch`；升级上游的完整流程见 [mosdns/UPSTREAM.md](../mosdns/UPSTREAM.md)。升级前必须更新兼容性报告并运行对应契约测试。

## 配置热重载

`mosdns/plugin/executable/config_manager` 提供以下受共享 Bearer Token 保护的内部 API：

| 路径 | 方法 | 用途 |
|---|---|---|
| `/plugins/config_manager/schema` | GET | 反射所有插件 Args 类型生成 JSON 配置 schema |
| `/plugins/config_manager/status` | GET | 当前插件 generation、配置文件、最近一次重载结果 |
| `/plugins/config_manager/current` | GET | 读取当前配置文件内容和 sha256 |
| `/plugins/config_manager/validate` | POST | 校验完整 YAML（构建临时 generation 后丢弃，不发布） |
| `/plugins/config_manager/apply` | POST | 校验 → 原子写配置文件 → 热重载（失败自动回滚文件） |
| `/plugins/config_manager/reload` | POST | 重新加载磁盘上的配置文件 |

热重载会保留所有 DNS 监听 socket，只重建非 server 插件；`udp_server`/`tcp_server`/`http_server`/`quic_server` 的监听配置变更会返回 `SERVER_CONFIG_CHANGED`，需要重启进程生效。`coremain` 的 generation 测试覆盖了插件关闭、校验不发布、监听变更拒绝等场景。

## Controller 配置中心与优选 IP 架构

- `controller/internal/mosdnsclient`：mosdns API 客户端；配置类请求使用独立长超时客户端，并保留 `ConfigError{Status,Code,Message}` 以区分 409 `SERVER_CONFIG_CHANGED` 等稳定错误码。
- `controller/internal/mosdnsconfig`：mosdns 配置版本管理（SQLite `mosdns_config_versions`，迁移 v3）。apply = validate → hot reload → 记录 active 版本；rollback 重新 apply 历史内容。版本唯一约束按配置 sha256 去重。
- `controller/internal/ippref`：Cloudflare/GitHub 优选 IP（迁移 v5 的 `ip_pref_runs`/`ip_pref_results`）。测速任务异步执行、进度写入内存并落库；导出 CSV/hosts/JSON；应用时调用 `rules.Service.ReplaceSourceRules`，一次性替换同来源生成的 answer 规则并发布单个版本。
- `controller/internal/rules/geosite.go`：极简 protobuf wire 解码器解析 geosite `.dat`（GeoSiteList → GeoSite → Domain），避免引入 v2ray 重型依赖；仅支持可映射为后缀域名的条目。
- 迁移版本：v2 规则/查询 schema，v3 配置版本表，v4 订阅 `format/dat_code`，v5 优选 IP 表，v6 数据库更新元数据 `managed_datasets` 与订阅 `managed_dataset` 列，v7 将历史 `::ffff:` 客户端地址归并为 IPv4 并合并设备/统计行。`Store.Migrate` 支持 v1→v7 逐级迁移，并在启动时校验基线表/列。
- `controller/internal/geodata`：下载并校验 GeoIP/GeoSite 数据库（默认 jsDelivr CDN，可配 GitHub 代理/自定义 URL），保存到 controller 数据目录 `datasets/`，每日定时更新；更新后刷新 managed GeoSet 路由订阅并异步刷新所有文本 URL 订阅。
- 本地 GeoSet 订阅（`rule_subscriptions.managed_dataset='geosite'`）：分类从保存的 geosite.dat 读取，仅允许 `route/upstream`；数据库更新后按新文件重新提取域名并发布。访问规则不再允许 DAT 格式。
- `controller/internal/upstreamprobe`：开启上游 `enable_pipeline` 前，向 `tcp://`/`tls://` 上游发送两个背靠背 DNS 查询，两个响应都返回才允许开启；开启 `enable_http3` 前，使用当前上游组引导 DNS 解析目标并通过 QUIC/UDP 443 发送真实 RFC 8484 DoH 请求，收到有效 DNS 应答才允许开启。mosdns `dynamic_forward.Upstream` 已支持并校验这两个字段（`enable_pipeline` 仅 tcp/tls，`enable_http3` 仅 https）。
- `controller/internal/netredirect`：可选的 53 端口 nftables 重定向管理（独立 `mosdns_redirect` 表），由系统设置开关控制；需要 `CAP_NET_ADMIN` 和主机 `nft`。
- 优选 IP 应用（`ippref`）：通过 `yaml.Node` 在现有 mosdns 配置中注入/替换 `ip_set` + `ip_pref_blackhole` 插件块，并确保 `forward_routes` 在 `dynamic_upstreams` 之后、`accept` 之前调用 hook；生成块必须放在 `forward_routes` 定义之前，否则 sequence 初始化时无法解析插件引用。应用走 controller 的配置版本/热重载链路，清除时写回空序列。
- 优选 IP 测速 URL：`KindConfig.test_url` 为完整 `https://` 下载地址；`normalizeConfig` 解析并回写 `test_host`/`test_path`/`port`，兼容旧的 host/path 配置。前端提供来自 XIU2/CloudflareSpeedTest 等公开项目的预设下拉及自定义链接输入。
- 监听端口变更：`config_manager` 新增 write-only `/write`（只写文件不热重载），controller 用它写入新的 `udp_server`/`tcp_server` 监听端口并提示重启；热重载链路继续拒绝监听变更。WebUI「重启 mosdns」通过 `internal/systemctl` 执行 `systemctl restart mosdns`，二进制安装会写入 polkit 规则允许 `mosdns-controller` 用户仅管理该 unit。
- 子路径部署：controller 的 `web.base_path` 支持把 WebUI/API 挂载在 `/mosdns` 等前缀下；前端构建使用相对资源路径并从 `<base>` 推导路由与 API 前缀，controller 注入 `<base>` 并剥离请求前缀。反向代理需将带前缀的原始路径转发到 controller，SSE 路径需关闭代理缓冲。
- 规则执行顺序：路由规则与路由订阅绑定共用唯一 priority；`validateRoutePriorityUnique` / `validateBinding` 在发布前检查冲突，前端也会自动推荐下一个可用值并阻止重复。
- 首页统计：`Summary` 增加最近 60 秒 QPS，`Latency` 返回每小时拦截/缓存命中数，`Top("blocked_domains")` 提供拦截域名 Top10；前端概览页按 luci-app-mosdns 风格渲染卡片和 Top 列表。
- 订阅文本解析兼容 hosts 与 Adblock 语法（`||domain^`、`@@` 例外跳过、`0.0.0.0 domain`），便于直接使用常见广告过滤源。
- 审计：WebUI 已移除审计页面/接口调用，后端仍保留 `admin_audit_logs` 用于安全追踪。
- 外部数据抓取（订阅、Cloudflare IP 段、GitHub DoH/hosts、GeoData 下载）统一限制为公网地址且仅允许 80/443 端口，防 SSRF；用户可配置的 URL 不会访问回环/私网/云元数据地址。

## 构建与测试

先安装 WebUI 依赖，然后运行：

```bash
npm --prefix web install
make test
make build
make race
```

Phase 1 的 race 命令已覆盖两个插件 skeleton 和 controller。后续行为变更必须先补充最窄范围测试，再执行受影响的更广测试。

## 密钥与端口

真实 secret 放在 `deploy/secrets/`，该目录只保留 `.gitkeep`。Compose 不得发布 mosdns `9091` 或 controller `8081`；仅 `53/udp`、`53/tcp`、`8080/tcp` 可发布到宿主机。
