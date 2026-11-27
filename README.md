# Pigo

Pigo 是一个只驱动 [`pi`](https://pi.dev) 的 AI 编码桌面客户端：会话时间线、Composer、设置、文件面板与终端都放在同一个原生窗口里，后端由 `pi` 负责实际的编码工作。

桌面端用纯 Go 实现，不依赖 cgo，界面由 GPU 原生的 MyGo 框架绘制，长会话的高频流式输出也能保持流畅。仓库同时附带一个自写的 Web 远程控制端（`web/`，React + TypeScript），可以在手机或另一台机器的浏览器里接管同一批会话。

Pigo 基于 [mcode](https://github.com/miniers/MCode)（Apache-2.0）改造而来，保留了它的桌面外壳与远程控制实现，产品定位与文案已经改为 Pigo。原始版权声明见 [NOTICE](NOTICE)。

## 系统要求

| 项目 | 要求 |
| :--- | :--- |
| 系统 | macOS 13.0 及以上 |
| 处理器 | Apple 芯片（arm64） |
| 构建工具 | Go 1.27 及以上 |
| 运行时依赖 | `pi` CLI（`npm install -g @earendil-works/pi-coding-agent`） |

## 构建

```sh
go tool mygo build
```

产物在 `dist/` 下，macOS 应用包为 `dist/darwin-arm64/Pigo.app`。构建配置见 [`mygo.json`](mygo.json)：应用名 `Pigo`、最低系统版本 `13.0`。

开发时可直接运行：

```sh
go tool mygo dev
```

macOS 上打包后建议再跑一次 `bash scripts/sign_local.sh`（`scripts/build.sh` 已自动调用）：
mygo 默认用 ad-hoc 签名，每次重建哈希都变，系统会把「桌面文件夹」等 TCC 授权作废并反复弹窗。
脚本用一张固定的本地证书重签，让授权挺过重建；首次重签后需要再允许一次。注意设置里的
「完全访问」是工具审批模式，和系统隐私授权无关。

## 远程控制

远程控制默认关闭。需要时在设置里打开，或在数据目录的 `config.json` 中设置 `remote.enabled`。打开后有三个入口：

- **局域网 HTTP**：默认监听 `0.0.0.0:43117`；
- **HTTPS**：配置 `remote.tls_listen`（建议 `0.0.0.0:8443`）与 `remote.tls_domain`，由内置 ACME 申请证书；
- **Tailscale**：设置 `remote.tailscale_enabled` 为 `true`，以 `remote.tailscale_hostname`（默认 `pigo`）加入 tailnet，不需要开放公网端口。

协议是 JSON-RPC 2.0 over WebSocket，机器可读契约见 [`docs/remote-control.schema.json`](docs/remote-control.schema.json)，说明见 [`docs/remote-control-protocol.md`](docs/remote-control-protocol.md)。

## 目录结构

| 路径 | 说明 |
| :--- | :--- |
| `cmd/pigo/` | 桌面端入口 |
| `cmd/pigo-server/` | 远程控制服务入口 |
| `internal/` | Go 后端与原生 UI（`ui`、`store`、`providers`、`remote` 等） |
| `web/` | React + TypeScript 远程控制前端 |
| `resources/` | 图标、字体、entitlements 等内嵌资源 |
| `scripts/` | 构建、打包与开发辅助脚本 |
| `docs/` | 使用引导、开发文档、远程控制协议与第三方组件说明 |

## 数据与调试

- **数据目录**：默认 `~/.pigo`，优先级依次为 `-data`、`PIGO_DATA`、设置里选择的目录；日志在 `<数据目录>/logs`。
- **调试**：`PIGO_PPROF=host:port` 启动 pprof 服务（仅绑定本机回环地址）；`PIGO_STARTUP_TRACE=1` 记录启动各阶段耗时。

## 文档

| 文档路径 | 说明 |
| :--- | :--- |
| [docs/user-guide.md](docs/user-guide.md) | 使用引导：安装、配置 `pi`、对接 Magpie 网关 |
| [docs/agent-install.md](docs/agent-install.md) | 给 AI agent 执行的安装与配置步骤 |
| [docs/dev/README.md](docs/dev/README.md) | 开发文档：各子系统的功能、实现方式和代码入口 |
| [docs/remote-control.schema.json](docs/remote-control.schema.json) | 远程控制协议的机器可读契约（JSON-RPC 2.0） |
| [docs/remote-control-protocol.md](docs/remote-control-protocol.md) | 远程控制协议说明，含 Web Push 离线推送 |
| [docs/THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md) | 第三方组件与资源许可清单 |
| [CHANGELOG.md](CHANGELOG.md) | 版本更新说明 |

## 许可证

本项目以 [Apache License 2.0](LICENSE) 授权，版权归属与衍生说明见 [NOTICE](NOTICE)。所用第三方组件及其许可证见 [docs/THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md)。
