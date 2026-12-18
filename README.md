# mosdns-webUI

本项目是 [LuoYe/mosdns-controller](https://github.com/luoye663/mosdns-controller) 的增强分支，基于 `mosdns` 插件系统扩展 DNS 数据面，提供面向局域网的 DNS 管理 Web UI：动态规则、订阅源、上游组、mosdns 可视化配置、GeoIP/GeoSet 数据库更新、Cloudflare/GitHub 优选 IP，以及可选的 AdGuard Home 前置与 DoH/DoT。

> [!NOTE]
> 本分支新增功能需要从源码构建；上游 Releases / Docker 镜像不包含这些改动。
> 原版项目：<https://github.com/luoye663/mosdns-controller>。
> 贡献者：见 [CONTRIBUTORS.md](CONTRIBUTORS.md)。


## 功能概览

- 动态白名单、黑名单和上游组路由，规则发布不重启 DNS 监听。
- 每个上游组使用独立缓存，黑名单检查位于缓存之前。
- 查询审计、SQLite 统计、SSE 实时查询流，以及每次实际采纳响应的 `upstream_tag`。
- controller 不可用时，mosdns 仍使用最近成功持久化的规则快照继续解析。
- mosdns 配置 schema 由插件参数反射生成，可通过受 token 保护的内部 API 校验并**热重载**（保留 DNS 监听，仅重建插件图）。
- WebUI 提供 mosdns 全参数可视化编辑器（schema 自动渲染插件参数 + YAML 高级模式）、校验、应用、配置版本历史/回滚。
- 订阅源支持普通文本/广告过滤列表和 V2Ray geosite `.dat`；DAT 仅用于路由规则，分类从本地已更新数据库读取。
- 内置优化默认配置：二进制默认监听 5335（预留给 AdGuard Home），`domestic_dns` / `oversea_dns` 分流组、ECS client_subnet、10 MiB 组缓存、bootstrap DNS、并发/超时保护与否定缓存。
- 可选 AdGuard Home 前置：AdGuard 监听 53、上游 `127.0.0.1:5335`，并可直接提供 DoH/DoT 与 ACME 自动续期（见 [docs/adguard-home.md](docs/adguard-home.md)）。
- GeoIP/GeoSet 数据库更新：每日自动/手动下载、镜像探测、未变化跳过；V2Ray geosite.dat 仅允许路由规则订阅，访问规则不再接受 DAT。
- 查询应答详情：`include_answers: true` 时可在查询日志查看 Answer 区 A/AAAA 记录（仅内存保留最近 1024 条）。
- 客户端地址归一化：IPv4-mapped `::ffff:a.b.c.d` 自动显示为 `a.b.c.d`，历史数据通过 schema v7 迁移清洗。
- Cloudflare 优选 IP：官方 IP 段抽样 TCP 测速 + 下载带宽测速，可展示/导出，或通过 `ip_set` + `black_hole` 把匹配响应改写为优选 IP。
- GitHub hosts 优化：DoH 解析 + TCP/TLS 证书校验测速，可导出 hosts，或通过 `black_hole` 按域名改写响应 IP，支持定时刷新与自定义 hosts 数据源。
- 规则版本历史自动只保留最近 10 条；路由订阅优先级即生成配置中的执行顺序。
- 管理员 session、CSRF 防护、内部 Bearer Token 和非 root 容器部署。
- 提供纯静态 ICP 备案展示页（`deploy/icp/`，默认 80 端口，无登录/无后端逻辑）。


> [!WARNING]
> 本项目包含 AI 辅助生成或修订的代码。维护者会对代码进行人工审查，但**不保证**代码不存在缺陷、漏洞、兼容性问题或合规风险。
>
> 本项目按“现状”提供，不附带任何安全承诺、生产适用性承诺或完整安全审计保证。若你计划将其用于生产环境，请自行完成代码审阅、部署测试。

## 获取源码

`mosdns/` 是**随仓库一起分发（vendored）**的定制 mosdns 源码，不再使用 Git submodule。首次克隆后即可直接构建：

```bash
git clone https://github.com/jin-ting2520/mosdns-webUI.git
cd mosdns-webUI
```

- mosdns 上游基线：官方 `IrineSistiana/mosdns` 的 `main` 分支 commit `9cfb7ce`（v5.3.4 之后的依赖/Go 版本更新）。
- 本项目在 `mosdns/` 中的定制改动（dynamic_rule_engine、query_audit、dynamic_upstream_registry、dynamic_address_family 等）同时以补丁形式保存在 `patches/mosdns/0001-managed-dns-custom-features.patch`，便于日后跟进上游。
- 升级 mosdns 上游的流程见 [mosdns/UPSTREAM.md](mosdns/UPSTREAM.md)。

该操作会更新根仓库记录的 mosdns 提交，提交根仓库变更前应完成相应测试并检查 `git status`。


## 注意事项

### 禁用 systemd-resolved

Ubuntu / Debian 默认启用了`systemd-resolved`,会占用 `127.0.0.53:53`,停止方法:

停止并禁用：

```bash
systemctl stop systemd-resolved
systemctl disable systemd-resolved
```

## 项目截图

概况：
![概况](docs/images/863033tUgzcbsgpZbMR5pz15r.webp)

查询日志：
![查询日志](docs/images/863033tUgzRP63ka9Agf8tw8v.webp)

规则管理：
![规则管理](docs/images/863033tUgwzKnhsX24Bk8dymW.webp)

上游DNS：
![上游DNS](docs/images/863033tUgyh64CxkmmNdIGEIJ.webp)

## 快速运行

二进制默认让 mosdns 监听 `5335/udp`、`5335/tcp`，预留给前置 AdGuard Home（监听 `53`，上游 `127.0.0.1:5335`）；管理界面占用 `8080/tcp`。如果不用 AdGuard，可把监听端口改回 `53`。请先停止或迁移已有 DNS 服务，并确认端口未被占用。

### 方式一（本分支推荐）: 源码构建二进制

本分支未发布独立 Release 包，请从源码构建。需要 Go 1.26+、Node/pnpm 和系统 `openssl`：

```bash
git clone https://github.com/jin-ting2520/mosdns-webUI.git
cd mosdns-webUI
make binary-package
sudo bash deploy/binary/package/install.sh
```

安装完成后访问 `http://<部署主机IP>:8080` 初始化管理员。默认 mosdns 监听 `5335`，供前置 AdGuard Home 使用；不用 AdGuard 时可在 WebUI 把监听端口改为 `53`。

### 方式二: 上游 Release 脚本（仅原版）

> 下面命令安装的是上游 LuoYe 原版，不包含本分支新增功能；仅用于对比或升级原版。

适用于使用 systemd 的 Linux `amd64`、`arm64` 主机。安装脚本会自动识别架构，下载并校验 [上游 Releases](https://github.com/luoye663/mosdns-controller/releases) 中的最新二进制包，然后安装并启动服务：

```bash
curl -fsSL https://raw.githubusercontent.com/luoye663/mosdns-controller/main/deploy/binary/install-release.sh | sudo bash
```

安装完成后访问 `http://<部署主机IP>:8080` 初始化管理员。需要安装指定版本时，使用 `curl` 下载脚本后通过 `VERSION` 环境变量执行，详见 [二进制部署说明](deploy/binary/README.md)。

### 方式三: 上游 Docker 发行包（仅原版）

> 上游 Docker 镜像不包含本分支新增功能；要使用本分支请用下方的源码 Docker 构建。

Docker 部署包包含版本匹配的 `docker-compose.yml`、mosdns 配置、controller 配置和镜像版本文件。主机需要 Docker Engine、Docker Compose v2 和 `openssl`：

```bash
curl -fLO https://github.com/luoye663/mosdns-controller/releases/latest/download/mosdns-manager-docker.tar.gz
curl -fLO https://github.com/luoye663/mosdns-controller/releases/latest/download/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
tar -xzf mosdns-manager-docker.tar.gz
cd mosdns-manager
umask 077
mkdir -p secrets
chmod 0700 secrets
openssl rand -hex 32 > secrets/mosdns_control_token
chmod 0444 secrets/mosdns_control_token
docker compose pull
docker compose up -d
```

部署包通过 `.env` 固定与 Release 对应的镜像版本，`mosdns/config.yaml` 和 `controller/config.yaml` 可在启动前修改。服务就绪后访问 `http://<部署主机IP>:8080`。DNS 使用宿主机的 `53/tcp` 和 `53/udp`，WebUI 使用 `8080/tcp`；这些端口必须未被其他服务占用。完整配置和升级方法见下方 [Docker部署](#docker部署)。

---

## 方式四: Docker 源码编译部署

### 1. 配置密钥和上游

在仓库根目录执行。共享 token 供 controller 与 mosdns 的内部 API 使用，必须保密且不能提交：

```bash
umask 077
mkdir -p deploy/secrets
chmod 0700 deploy/secrets
openssl rand -hex 32 > deploy/secrets/mosdns_control_token
# Compose 的 file secret 会保留此文件权限；两个非 root 容器均需读取它。
chmod 0444 deploy/secrets/mosdns_control_token
```

`deploy/secrets/` 保持为 `0700`，token 文件可供容器内的非 root 服务读取，但普通宿主机用户不能访问该目录。不要将 token 写入 Compose 文件或提交到 Git。

mosdns 配置由 `deploy/mosdns/config.yaml.tmpl` 统一生成。
1. 执行 `make configs` 会生成 Compose、本地和集成测试配置；
2. `make binary-package` 会生成包内二进制配置。
3. 二进制模板默认预置 `domestic_dns`（阿里/DNSPod DoH）与 `oversea_dns`（Google/Quad9/Cloudflare DoH，经本机 SOCKS5，默认组）；首次启动后可通过 WebUI 管理上游组、切换默认组，保存会原子热加载并清空对应缓存，无需重启 mosdns。


### 2. 构建并启动

```bash
docker build \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  --tag luoye663/mosdns-manager:latest \
  mosdns
docker build \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  --file controller/Dockerfile \
  --tag luoye663/mosdns-controller:latest \
  .
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml ps
docker compose -f deploy/docker-compose.yml logs --tail=100 mosdns controller
```

状态为 `healthy` 后，访问 `http://<部署主机IP>:8080`。仅 `53/udp`、`53/tcp` 与 `8080/tcp` 映射到宿主机；mosdns API `9091` 和 controller ingest `8081` 仅在 Compose 内部网络开放。

如果需要通过 SOCKS5 代理拉取基础镜像或下载构建依赖时，可在运行 Docker 命令的终端设置：

```bash
export ALL_PROXY=socks5://127.0.0.1:10808
docker build --build-arg GOPROXY=https://goproxy.cn,direct --tag mosdns-manager-mosdns:latest mosdns
docker build --build-arg GOPROXY=https://goproxy.cn,direct --file controller/Dockerfile --tag mosdns-manager-controller:latest .
docker compose -f deploy/docker-compose.yml up -d
```


停止服务但保留规则快照、缓存和 SQLite 数据：

```bash
docker compose -f deploy/docker-compose.yml down
```



## 方式五: 手动编译部署

`deploy/binary/` 保存原生 systemd 部署所需的模板：服务文件、配置、安装脚本与说明。

`make binary-package` 将它们与当前平台的 `mosdns`、嵌入 WebUI 的 `controller` 二进制一起生成至 `deploy/binary/package/`，同时创建可传输的 `.tar.gz`；生成物被 Git 忽略，不含 token、SQLite 数据、缓存或规则快照。

```bash
npm --prefix web ci
make binary-package
# 交叉编译示例：make binary-package BINARY_GOOS=linux BINARY_GOARCH=arm64
make binary-copy BINARY_HOST=root@dns-host
```

在目标机进入复制后的目录并安装：

```bash
sudo ./install.sh
sudo systemctl start mosdns.service mosdns-controller.service
```

### 额外一些说明

安装脚本创建最小权限服务用户、运行数据目录和共享 token，并将 [mosdns.service](deploy/binary/mosdns.service) 与 [mosdns-controller.service](deploy/binary/mosdns-controller.service) 安装到 `/etc/systemd/system/`。

二进制默认预置 `domestic_dns`（阿里/DNSPod DoH）与 `oversea_dns`（Google/Quad9/Cloudflare DoH，经本机 SOCKS5，默认组）；DNS `5335/tcp`、`5335/udp` 与 WebUI `8080/tcp` 对外监听，mosdns API `9091` 和 controller ingest `8081` 仅监听 `127.0.0.1`。详细目录结构与升级说明见 [deploy/binary/README.md](deploy/binary/README.md)。

首次启动后，访问 `http://<部署主机IP>:8080` 初始化管理员，并使用 `curl -fsS http://127.0.0.1:8080/health/ready`、`dig @127.0.0.1 example.com A` 与 `dig @127.0.0.1 example.com A +tcp` 验证服务。

升级前备份 `/etc/mosdns-manager`、`/var/lib/mosdns` 和 `/var/lib/mosdns-controller`；详见 [升级说明](docs/upgrade.md) 与 [恢复说明](docs/recovery.md)。


### 查看二进制部署的服务日志：

```bash
# 实时跟随两个服务
sudo journalctl -fu mosdns.service -u mosdns-controller.service
# 查看本次启动后的日志
sudo journalctl -b -u mosdns.service -u mosdns-controller.service
# 仅查看近期错误
sudo journalctl -p err..alert -u mosdns.service -u mosdns-controller.service
```

## 安装后操作

### 创建首个管理员

首次访问 `http://<部署主机IP>:8080` 时，WebUI 会显示管理员初始化页面。设置用户名和至少 8 个字符的密码后会自动登录。

也可使用 CLI 初始化。命令中的密码会出现在 shell 历史记录中，生产环境应使用受控终端并在执行后清理历史记录。

```bash
docker compose -f deploy/docker-compose.yml exec controller \
  controller create-admin \
  -config /etc/mosdns-controller/config.yaml \
  -username admin \
  -password '请替换为高强度密码'
```

管理员只能初始化一次；完成后首次初始化接口会关闭。首次使用前，应先在 WebUI 确认系统状态和当前规则版本，再让局域网客户端使用该主机作为 DNS 服务器。

```

## 本地编译与测试

开发环境需要 Go `1.26.5` 或兼容版本、Node.js 22、npm 和 Docker Compose。mosdns 的 `go.mod` 基线为 Go `1.24.9`，controller 为 Go `1.25.0`。

安装 WebUI 依赖后，可执行完整的本地构建检查：

```bash
npm --prefix web ci
make test
make build
make race
make lint
```

常用目标：

| 命令 | 用途 |
|---|---|
| `make test` | Go 单元测试与 WebUI 类型检查 |
| `make build` | 编译 mosdns、controller，并构建 WebUI 静态资源 |
| `make race` | dynamic_rule_engine、query_audit 和 controller 的 race 检查 |
| `make lint` | Go vet 与 WebUI 类型检查 |
| `make web-embed` | 构建 WebUI 并同步到 controller 的 `go:embed` 静态目录 |
| `make compose-up` | 前台构建并启动完整 Compose 环境 |
| `make compose-down` | 停止 Compose 环境并保留命名卷 |

如需得到本机可直接执行的二进制文件：

```bash
mkdir -p bin
go -C mosdns build -o ../bin/mosdns .
go -C controller build -o ../bin/controller ./cmd/controller
```

### 本地运行完整服务(开发时)

`deploy/local/` 提供不依赖 Docker 的开发配置。它只监听本机回环地址，端口为 DNS `5353`、WebUI/API `18080`、内部 ingest `18081`、mosdns API `19091`，所有本地数据均写入被 Git 忽略的 `.local/`。配置中的公开 DoH 仅用于开发功能验证，不应用于生产。

先执行初始化，然后在两个终端分别运行以下命令：

```bash
make local-init
make local-mosdns
```

```bash
make local-controller
```

也可使用 `make local-up` 同时启动两项服务。服务启动后访问 `http://127.0.0.1:18080` 创建首个管理员；也可以在第三个终端运行 `make local-create-admin`。本地 DNS 验证命令为 `dig @127.0.0.1 -p 5353 example.com A`。

`make local-clean` 仅删除 `.local/` 下的本机开发数据库、缓存、快照和 token，不会影响 Docker Compose 的命名卷。WebUI 的生产静态资源会在 `controller/Dockerfile` 构建镜像时嵌入 controller；执行 `npm --prefix web run dev` 后，Vite 会将 `/api` 请求反代到本地 controller `http://127.0.0.1:18080`。可通过环境变量覆盖后端地址，例如 `VITE_API_PROXY_TARGET=http://127.0.0.1:8080 npm --prefix web run dev`。

## 集成环境验证

集成 Compose 会启动一个 CoreDNS mock upstream，并仅开放 `5353/udp` 和 `5353/tcp`。配置只预置 `default_dns` 组，不访问公共 DNS；需要额外上游组的测试会在运行时创建：

```bash
umask 077
mkdir -p deploy/secrets
chmod 0700 deploy/secrets
openssl rand -hex 32 > deploy/secrets/mosdns_control_token
chmod 0444 deploy/secrets/mosdns_control_token
make configs
docker compose -f deploy/docker-compose.integration.yml --profile integration up --build
```

另一个不依赖 Docker 的真实 mosdns 集成测试入口：

```bash
go -C mosdns test -v ./tests/integration
```

更多测试范围和清理方式见 [tests/integration/README.md](tests/integration/README.md)。

## 配置、数据与运维

### mosdns 配置中心（WebUI「mosdns 配置」）

- 配置格式为 **mosdns v5**：官方顶层全局配置只有 `log`（level/file/production）、`api`（http）、`include` 和 `plugins` 四类。页面只显示前三类全局配置（字段同时显示中文说明和英文键名），插件参数由规则/上游/DNS 设置页面维护。
- 原「系统设置」中的 DNS 解析、缓存、否定缓存、地址族策略、并发保护、监听端口和 53 重定向已全部移动到本页；系统设置只保留查询日志/数据库维护。
- **可视化表单**：根据运行中 mosdns 的 `config_manager/schema` 自动渲染全局配置项；需要完整配置时使用「高级：完整 YAML」模式（会保留全部 `plugins`）。
- **校验与热重载**：应用前先由 mosdns 构建临时插件图校验，成功后原子写配置文件并热重载；reload 失败会自动回滚配置文件。DNS 监听不中断，旧插件图会在在途查询结束后关闭。`log.file`/`log.level` 会写入 YAML，但日志输出属于启动配置，需要重启 mosdns 才会切换；文件建议使用 `/var/lib/mosdns/mosdns.log`（mosdns 服务有写权限）或留空由 journald 收集。`/var/log` 不在服务可写范围内。
- **YAML 与运行时数据**：这里的 YAML 是启动/引导配置。规则和上游组由 WebUI 通过动态插件 API 热更新，并持久化到 `/var/lib/mosdns/dynamic-rules.json` 和上游注册表快照；mosdns 重启时从这些快照恢复，因此规则/上游变更<strong>不会</strong>写回 YAML。配置页底部提供「运行时生效状态」卡片，可查看规则快照版本、上游注册表版本和优选 IP black_hole 应用状态。
- **监听变更需重启**：`udp_server`/`tcp_server`/`http_server`/`quic_server` 或 include 的监听地址变化会返回 409 `SERVER_RESTART_REQUIRED`，需重启 mosdns 进程；页面提供「重启 mosdns」按钮（systemd 安装会配置 polkit 规则允许 controller 用户重启 mosdns.service）。
- **版本历史**：每次应用保存配置版本（sha256/操作人/时间），支持一键回滚并热重载。controller 首次连接时会自动把运行中的配置登记为基线版本。
- **权限**：二进制安装在 `/etc/mosdns-manager/mosdns`（目录 `0770 root:mosdns-manager`、配置 `0660`），mosdns 服务需要对配置文件有写权限；Compose 使用 `mosdns-config` 可写卷。

### 订阅源与 `.dat` 支持

- 文本订阅：每行一个域名（支持 `#` 注释），上传 `.txt` 或填写 HTTP(S) URL；同时兼容 hosts（`0.0.0.0 domain`）和 Adblock（`||domain^`）格式，可直接使用常见广告过滤源。
- **V2Ray geosite.dat 只用于路由规则**：先在「数据库更新」页更新本地 GeoSet 数据库，然后在路由规则订阅中从已保存的 geosite.dat 分类列表选择；访问规则/黑名单只支持文本/广告过滤源，不再提供 geosite.dat 选项。
- 黑名单/广告过滤：订阅地址提供常用广告过滤源下拉（anti-ad、StevenBlack hosts、AdGuard DNS filter 等），支持多选/自定义输入，一次可添加多个来源。
- 本地 GeoSet 订阅在数据库更新后会自动用新数据刷新并重新发布；文本 URL 订阅也会在数据库更新后触发一次刷新。
- `GeoIP.dat` 保存在数据库更新页，可用于查看/后续 IP 分流扩展；当前域名规则引擎不直接消费 GeoIP CIDR。
- 规则版本只保留最近 10 条（active + 9 条历史），更早版本及其规则明细会自动清理。
- **优先级作用域**：规则匹配分为 access（白名单/黑名单）、answer（自定义解析）、logging（不记录）、route（路由）四个独立维度，dynamic_rule_engine 每类分别匹配后再按固定流程执行；优先级只在同一维度内比较，**不需要跨类别全局唯一**。只有路由规则与路由订阅源共享同一执行顺序且必须唯一；白名单在黑名单同优先级时优先。Cloudflare/GitHub 优选 IP 属于 forward_routes 的 ip_set/black_hole，不参与规则优先级。

### 数据库更新（WebUI「数据库更新」）

- 支持手动「检查并更新」与每天定时自动更新 GeoSet/GeoIP 数据库：
  - 更新周期（每天）、更新时间（0–23 点）；
  - GeoIP 类型：全量（所有国家 + 私有 IP）或轻量（中国大陆 + 私有 IP）；
  - GitHub 代理：无法直连 GitHub 时填写代理前缀；
  - 可自定义 GeoSet/GeoIP 下载地址，默认使用 jsDelivr CDN，避免 GitHub raw 在部分网络下超时。
- 更新后自动刷新受管理的 GeoSet 路由订阅，并刷新文本域名订阅链接（黑/白名单和路由文本源）。
- 下载前会探测镜像并比较文件大小：数据库未变化时直接跳过下载（通常几秒完成）；镜像较慢或超时会自动切换备用地址，页面实时显示「检测镜像/下载/保存/刷新订阅」进度。
- 下载使用 SSRF 防护（仅公网地址、限制 80/443、限制响应大小），文件保存到 controller 数据目录的 `datasets/`。

### 上游 DNS 管线复用（enable_pipeline）

- 每个上游节点新增「管线复用」开关，仅对 `tcp://` 与 `tls://` 上游生效。
- 开启前会先向该 DNS 发送两个背靠背的查询检测是否支持 RFC 7766 查询管线；检测失败不会开启，并显示具体原因。开启后保存上游组即可热加载。

### 上游 DNS HTTP/3（enable_http3）

- 每个上游节点新增「HTTP/3」开关，仅对 `https://`（DoH）上游生效，对应 mosdns 的 `enable_http3`（DoH3 / QUIC）。
- 开启前 controller 会使用本组引导 DNS 解析上游域名，并实际发送一次 HTTP/3（UDP 443）DoH 探测；只有收到有效的 DNS 应答才会开启，否则保持关闭并显示失败原因。
- 探测与 mosdns 运行时行为保持一致：`HTTP/3` 基于 UDP，**不经过 SOCKS5 代理**；如果开启后上游不可达，关闭 SOCKS5 或恢复直连 UDP 443，再重新开启探测。

### 优选 IP（WebUI「网络加速」）

- **Cloudflare**：每次运行自动抓取 Cloudflare 官方 `ips-v4`/`ips-v6` 最新网段并随机抽样，TCP 连接测延迟/丢包，按延迟排序后对候选做固定 IP + SNI 的下载带宽测速，输出低延迟高带宽 IP。应用时使用 `ip_set + black_hole` 按**响应 IP** 匹配，自动覆盖所有解析到 Cloudflare 网段的域名，无需维护域名列表。
- **GitHub hosts**：通过可配置 DoH 端点解析 GitHub 域名（A/AAAA），可选自定义 hosts 数据源；对每个候选 IP 做 TCP 测速和 **TLS 证书校验**（SNI=域名），每个域名选择最快 IP；应用时按 `qname full:` 精确匹配域名。
- **black_hole 与 answer 规则**：当前统一使用 `black_hole`（返回 TTL=300 的静态 A/AAAA），一个 hook 同时处理 Cloudflare 响应 IP 和 GitHub 域名，配置简单且能覆盖 Cloudflare 全域。旧 answer 静态规则可配置 TTL/优先级且能在规则页看到，但只能命中明确域名，无法按响应 IP 覆盖所有 Cloudflare 域名；因此 Cloudflare 必须用 black_hole，GitHub 两种都可行，本项目保留 black_hole 统一实现。
- 结果可查看、导出 CSV/hosts/JSON。点击「应用 black_hole 规则」后，controller 会把优选结果写入 mosdns 配置并热重载：
  - Cloudflare：生成 `ip_pref_cf_set`（`ip_set`，Cloudflare 官方网段）+ `ip_pref_blackhole` 序列，响应 IP 命中 Cloudflare 网段时改写为优选 IP；
  - GitHub：按 `qname full:<域名>` 匹配，命中后改写为对应域名的优选 IP；
  - 生成的插件块位于 `forward_routes` 中 `dynamic_upstreams` 之后、`accept` 之前，因此只改写真响应，不改变路由；可随时「清除已应用」恢复。
- 支持按类型配置自动刷新间隔、并发数、超时、延迟阈值、TopN、TTL 和优先级。所有外部数据源 URL 均通过 SSRF 防护（仅公网 IP/端口 80/443，限制重定向）。
- 不内置或复制 CloudflareSpeedTest（GPL-3.0）代码/数据，也不内置 GitHub520 内容（仓库无 license）；仅实现独立算法并允许用户填写数据源地址。

### 系统设置：监听端口与 53 重定向

- DNS 解析、缓存、地址族、并发保护、监听端口与 53 重定向均已移动到「mosdns 配置」页；「系统设置」只保留查询日志保留天数、数据库上限和清空日志。
- 修改监听端口会通过 `config_manager` 的 write-only 接口写入配置，但**需要重启 mosdns 服务**才能生效（监听变更不支持热重载）；页面提供「重启 mosdns」按钮。
- 当 53 被 Clash/systemd-resolved 占用时，可开启重定向：controller 通过主机 `nftables` 创建 `mosdns_redirect` 表，把 53/UDP+TCP 重定向到配置的 mosdns 端口。二进制安装的 systemd 单元已授予 `CAP_NET_ADMIN`，并通过 polkit 规则允许 controller 用户重启 mosdns；关闭开关会删除该表。

### 首页运行概览

首页按 luci-app-mosdns 风格展示 DNS 查询总数（含实时 QPS/平均处理耗时）、拦截总数及占比、缓存命中及命中率、平均延迟，以及查询域名 Top 10、拦截域名 Top 10、活跃客户端 Top 10；新增「上游 DNS 状态」展示每个上游组的在途/并发上限，以及各上游节点的健康状态、24 小时实际转发查询数、查询占比、平均/峰值延时、错误数与错误率、最近成功/最近请求时间。审计页面已从 WebUI 移除，后端仍保留安全审计记录（不占用界面）。

### 优化默认 mosdns 配置

二进制默认预置两组上游：`domestic_dns`（阿里 + DNSPod DoH）、`oversea_dns`（Google + Quad9 + Cloudflare DoH，经 SOCKS5，默认组）；Compose/local/integration 仍使用 mock/阿里默认组。默认并发保护 2048/512、查询预算 3s、否定缓存 30s、DoH bootstrap `223.5.5.5:53`，并启用动态规则、查询审计、双栈地址族与热重载能力。

- 二进制默认 `include_answers: true`，查询详情可查看 Answer 区 A/AAAA 记录；应答诊断只保留在 controller 内存（最近 1024 条），controller 重启或缓存淘汰后旧查询无法再查看。

- 生产 Compose：`deploy/docker-compose.yml`。
- mosdns 配置模板：`deploy/mosdns/config.yaml.tmpl`（compose/local/integration）与 `deploy/mosdns/config.binary.yaml.tmpl`（二进制生产默认，监听 5335、默认 `oversea_dns`、回答审计开启）；运行配置由 `make configs` 或 Release 部署包生成。
- controller 配置模板：`deploy/controller/config.yaml.tmpl`；运行配置由 `make configs` 或 Release 部署包生成。
- 持久化数据：Compose 命名卷 `mosdns-state`（快照和缓存）与 `controller-state`（SQLite）。
- 密钥目录：`deploy/secrets/`，只保留 `.gitkeep`，实际 token 被 Git 忽略。
- 运维、备份恢复、升级与故障诊断分别见 [operations](docs/operations.md)、[recovery](docs/recovery.md)、[upgrade](docs/upgrade.md) 与 [troubleshooting](docs/troubleshooting.md)。

## Contributors

- **LuoYe** ([@luoye663](https://github.com/luoye663))：原项目 `mosdns-controller` 作者，动态规则/上游组/配置中心/查询统计等基础实现。
- **jinting** ([@jin-ting2520](https://github.com/jin-ting2520))：本分支维护者，负责 AdGuard Home 前置、DoH/DoT 与 ACME、GeoData 更新、优选 IP 页面、配置运行时状态、订阅编辑、客户端地址归一化与生产默认配置等增强。
- **IrineSistiana** ([@IrineSistiana](https://github.com/IrineSistiana))：`mosdns` 上游作者。
- **AdguardTeam** ([@AdguardTeam](https://github.com/AdguardTeam))：AdGuard Home 上游项目。
- **DeepSeek Harness / DSH**：AI 辅助开发与代码审查工具。

完整说明与第三方边界见 [CONTRIBUTORS.md](CONTRIBUTORS.md)。

## 版本与许可证

- mosdns 上游基线：官方 `main` commit `9cfb7ce`（v5.3.4 之后），定制改动见 `mosdns/UPSTREAM.md` 与 `patches/mosdns/`。
- 兼容性审计：[docs/mosdns-v5.3.4-compatibility.md](docs/mosdns-v5.3.4-compatibility.md)。
- 开发说明：[docs/development.md](docs/development.md)。
- GPL 边界：[docs/license-boundary.md](docs/license-boundary.md)。
- 不得提交 token、密码、真实私有 DoH URL、生成的 secret 文件或 DNS 数据。
