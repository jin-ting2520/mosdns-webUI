# Contributors

`mosdns-webUI` 是 [LuoYe/mosdns-controller](https://github.com/luoye663/mosdns-controller) 的增强分支。
感谢原项目、上游依赖以及所有提交问题、建议和代码的贡献者。

## 项目维护

| 角色 | 贡献者 | 说明 |
|---|---|---|
| 原项目作者 | [@luoye663](https://github.com/luoye663) | `mosdns-controller` 基础架构：动态规则、上游组、配置中心、查询审计/统计、部署与测试体系。 |
| 本分支维护者 | [@jin-ting2520](https://github.com/jin-ting2520) | 本分支的生产增强与维护：AdGuard Home 前置、DoH/DoT、ACME、GeoIP/GeoSet 更新、优选 IP、订阅编辑、运行时状态、客户端 IP 归一化、生产默认配置。 |

## 上游项目

| 项目 | 作者/组织 | 用途 |
|---|---|---|
| [mosdns](https://github.com/IrineSistiana/mosdns) | [@IrineSistiana](https://github.com/IrineSistiana) | DNS 数据面与插件框架；本仓库 `mosdns/` 为基于官方 `9cfb7ce` 的定制 vendored 源码。 |
| [AdGuard Home](https://github.com/AdguardTeam/AdGuardHome) | [@AdguardTeam](https://github.com/AdguardTeam) | 可选的 53 端口 DNS/DoH/DoT 前置。 |
| [acme.sh](https://github.com/acmesh-official/acme.sh) | [@acmesh-official](https://github.com/acmesh-official) | ACME 证书签发与自动续期。 |
| [Naive UI](https://www.naiveui.com/) / [Vue 3](https://vuejs.org/) / [Vite](https://vitejs.dev/) | 各自社区 | WebUI。 |
| [ECharts](https://echarts.apache.org/) | Apache | 概览图表。 |

## 思路与数据来源说明

- Cloudflare 优选 IP 的测速思路参考了 [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest)（GPL-3.0），但**没有复制其代码或数据**，本项目为独立实现。
- GitHub hosts 优化参考了 GitHub520 类项目的思路；GitHub520 仓库未声明 license，本项目**不内置其数据**，仅允许用户自行填写 hosts 数据源。
- GeoIP/GeoSite 数据由用户在「数据库更新」页配置 URL 下载，默认使用 jsDelivr 镜像；数据版权归各自上游项目。

## AI 辅助说明

本项目包含 AI 辅助生成或修订的代码和文档，维护者会进行人工审查，但不对完整性、安全性或生产适用性作保证。详见 README 的“现状”声明。

## 参与贡献

1. Fork 本仓库并从 `main` 创建分支；
2. 修改后运行 `make test`、`make race`、`make lint`，涉及 WebUI 时运行 `cd web && npm run typecheck && npm run build`；
3. 提交 Pull Request，说明变更动机、影响范围和验证方式；
4. 不要提交 token、密码、真实私有 DoH URL、生成的 secret 文件或 DNS 数据。
