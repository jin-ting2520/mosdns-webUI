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
- 迁移版本：v2 规则/查询 schema，v3 配置版本表，v4 订阅 `format/dat_code`，v5 优选 IP 表。`Store.Migrate` 支持 v1→v5 逐级迁移，并在启动时校验基线表/列。
- 外部数据抓取（订阅、Cloudflare IP 段、GitHub DoH/hosts）统一限制为公网地址且仅允许 80/443 端口，防 SSRF；用户可配置的 URL 不会访问回环/私网/云元数据地址。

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
