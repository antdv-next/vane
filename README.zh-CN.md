<div align="center">
  <img src="docs/logo.svg" width="96" height="96" alt="Vane 标志" />
  <h1>Vane</h1>
  <p><strong>本地优先的多 Agent 编程工作台，每一步清晰可见。</strong></p>
  <p><a href="./README.md">English</a> · <strong>简体中文</strong></p>
  <p>
    <a href="https://github.com/antdv-next/vane"><img src="https://img.shields.io/badge/GitHub-antdv--next%2Fvane-181717?logo=github" alt="Vane GitHub" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/antdv-next/vane" alt="MIT 许可证" /></a>
  </p>
  <p>
    <a href="#-功能特性">功能特性</a> ·
    <a href="#-界面预览">界面预览</a> ·
    <a href="#-快速开始">快速开始</a> ·
    <a href="#架构">架构</a> ·
    <a href="#-开发">开发</a> ·
    <a href="#参与贡献">参与贡献</a>
  </p>
</div>

**Vane**（原 *Antdv Next X-Chat*）是一个本地优先的桌面与 Web 编程工作台，通过 [Agent Client Protocol（ACP）](https://agentclientprotocol.com) 连接本机已安装的 **Claude Code**、**Codex**、**Qoder**、**Antigravity**、**OpenCode**、**Grok Build**、**Command Code**、**Pi**、**Oh My Pi**、**CodeBuddy** 以及自定义编程 Agent。

<p align="center">
  <a href="https://vane.antdv-next.com">
    <img src="docs/hero-zh.png" alt="Vane — 让所有编程 Agent，在透明中交付。" width="96%" />
  </a>
</p>

## ✨ 功能特性

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>🧭 按工作目录聚合 · 多 Agent 同屏并行</h3>
      <p>会话按本地工作目录分组，支持多个 ACP Agent 同时协作。支持对话中途热切换 Agent、斜杠命令、模型与深度思考档位切换、图片附件，以及通过 <code>session/load</code> 恢复本地历史会话。</p>
    </td>
    <td width="50%" valign="top">
      <h3>🔍 结构化操作链 · 行级内联 Diff</h3>
      <p>告别终端黑盒日志。思考过程、执行计划、工具调用、终端输出与行级代码 Diff 快照均以结构化卡片实时流式展开，关键改动一眼可审。</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>🛡️ 细粒度实时权限控制</h3>
      <p>工具权限确认条直接呈现在输入框上方，随时在<strong>每次确认</strong>、<strong>自动批准</strong>与<strong>完全访问</strong>之间切换，权限模式通过 ACP 实时同步给 Agent。</p>
    </td>
    <td width="50%" valign="top">
      <h3>🤖 Bot 角色与协作空间（Space）</h3>
      <p>支持创建带独立 <code>SOUL.md</code> / <code>MEMORY.md</code> 的可复用 Bot 角色，并组建多 Bot 协作空间，支持 <code>@</code> 提及、任务派发、<code>space_wake</code> 交接与分片分页会话存储。</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>🗂️ 侧边代码工作区 & Git Worktree</h3>
      <p>集成 Catppuccin 图标文件树、工作区全文搜索、CodeMirror 6 编辑器（停靠或独立窗口，<code>⌘S</code>/<code>Ctrl+S</code> 保存）与内置终端；支持一键创建隔离 <strong>Git Worktree</strong> 并审查、合并或清理。</p>
    </td>
    <td width="50%" valign="top">
      <h3>🖥️ 单二进制兼顾桌面端与浏览器</h3>
      <p>应用内置前端与 Node.js sidecar，从 Dock 启动也能读取登录 Shell 环境；运行 <code>vane serve</code> 即可在局域网浏览器中打开完全一致的界面。</p>
    </td>
  </tr>
</table>

## 📸 界面预览

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/trace-diff-dark.png" alt="结构化操作链与内联代码 Diff 快照" width="100%" />
      <br />
      <sub><strong>结构化操作链与内联 Diff</strong> — 搜索、改码、单测执行与代码变更行级可查。</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/agent-picker-dark.png" alt="会话内热切换 Agent 的 Agent 与模型选择器，左侧为 Agent 导轨，右侧为模型列表" width="100%" />
      <br />
      <sub><strong>同会话热切换本地 Agent</strong> — 一个选择器在 Claude Code、Codex、Qoder 等本地 Agent 间交接上下文。</sub>
    </td>
  </tr>
</table>

<details>
  <summary>展开更多截图（工具权限确认条 & 并排代码工作区）</summary>
  <br />
  <table>
    <tr>
      <td width="50%" align="center">
        <img src="docs/screenshots/permission-dark.png" alt="深色主题下输入框上方的工具权限请求" width="100%" />
        <br />
        <sub><strong>实时权限控制</strong> — 工具审批条直接浮现在输入台上方。</sub>
      </td>
      <td width="50%" align="center">
        <img src="docs/screenshots/workspace-dark.png" alt="工作目录侧栏、对话与 CodeMirror 6 编辑器并排" width="100%" />
        <br />
        <sub><strong>集成代码工作区</strong> — 工作目录侧栏、对话与 CodeMirror 6 编辑器三栏并排协作。</sub>
      </td>
    </tr>
  </table>
</details>

## 📦 快速开始

克隆仓库后运行 `pnpm install`。使用 `pnpm dev` 启动桌面应用，或使用 `pnpm serve` 在浏览器中打开工作台。

在浏览器使用时，打开 `vane serve` 打印的网址。

```bash
vane serve                                          # 本机 4311 端口，随机令牌
vane serve -addr 0.0.0.0:4311 -token '<your-token>'  # 允许局域网访问
vane serve -no-auth                                 # 用于本地开发
vane serve -pair -remote-url https://mac.example.com  # 用自有域名做端到端加密远程配对
```

配对链接与审批通知默认打开托管在 `https://antdv-next.github.io/vane/app` 的远程工作台（`https://antdv-next.github.io/vane/` 为项目落地页，并会自动兼容跳转旧版 `?pair=` / `?host=` 链接）；选择「自定义 / Tailscale」方式时会改用你自己的地址，而在「设置 → 远程控制」里二维码旁的「配对链接域名」（或 `-remote-webapp-url`、`X_CHAT_WEBAPP_URL`）填写的域名始终优先。远程控制监听端口本身就带着这套页面，反代过去即可，无需另外托管。

## 外部 Agent 接入

桌面端可在「设置 → Agent 接入」中允许其他机器上的 Agent 凭凭证连接本机。连接复用远程控制的监听端口与中继，全程端到端加密。当前版本只支持连接与凭证校验，任务执行会在后续版本开放。

- 凭证只能在桌面端设置页生成，只显示一次，本机只保存哈希；没有对应的命令行或 HTTP 接口。`vane serve` 不支持 Agent 接入，也会忽略桌面端已保存的开关。
- 默认由持有凭证的一方审批任务的权限请求，请只把凭证交给信任的对象。允许的工作目录只限制任务从哪里启动，不是系统沙箱。
- 本机上的程序与 Vane 使用同一个系统用户，理论上可以改写配置文件。Vane 运行时不会重新读取这些文件，启动时发现改动会停用接入并等待确认，但无法完全防止。

## Git Worktree

在 Git 仓库中，新对话底栏可启用 **Worktree**，创建隔离分支或挂接已有 Worktree。点击会话顶部的 Worktree 分支可查看改动、合并或压缩合入，以及清理。删除对话时默认保留 Worktree，勾选后才一并清理。

工作区文件树支持通过右键菜单新建、重命名和删除文件或文件夹。

## 架构

```mermaid
flowchart LR
  UI["Vue 3 前端<br/>(Antdv Next + Antdv X)"] <-->|"桌面端: Host.*<br/>Web 端: HTTP + SSE"| Host["Go 宿主<br/>(mygo)"]
  Host <-->|"stdio NDJSON"| Sidecar["Node.js Sidecar<br/>(ACP 桥接)"]
  Sidecar <-->|"stdio ACP"| Agents["本地编程 Agent<br/>(Claude Code, Codex, Qoder, ...)"]
```

- **Go 宿主（`mygo`）**负责桌面窗口、会话存储、HTTP/SSE 服务与 Node.js sidecar 生命周期。
- **Node.js Sidecar** 打包为单一内嵌 `.mjs` 文件，运行时释放至缓存目录，统一处理 ACP 握手、流式事件与权限请求，同一 Agent 的多个会话共享一个子进程。
- **统一传输与归约**：`web/src/api.ts` 自动在桌面端 `Host.*` 与 Web 端 `POST /api/call/<Method>` + `GET /api/push`（SSE）之间切换，`web/src/transcript.ts` 用同一个 reducer 处理历史回放与实时事件。

## 配置与数据

| 操作系统 | 默认数据目录 |
| --- | --- |
| **macOS** | `~/Library/Application Support/Vane` |
| **Linux** | `~/.config/Vane` |
| **Windows** | `%AppData%\Vane` |

可用 `X_CHAT_DATA` 指定其他数据目录；在 `serve` 模式下可用 `X_CHAT_TOKEN` 设置访问令牌，`-token` 和 `-no-auth` 优先。

- `settings.json` 保存主题、发送快捷键、默认权限、最近使用的目录、默认 Agent、Node.js 路径，以及内置或自定义 Agent 的命令、参数和环境变量。可通过设置界面修改。
- `index.json` 和 `conversations/<id>.json` 保存本地会话。写入采用原子操作，落盘前会合并流式增量、工具更新、计划和权限结果。

## 🛠 开发

使用 Node.js 22.6 或更新版本。pnpm 和 Go 版本分别见 `package.json` 与 `go.mod`。

```bash
git clone https://github.com/antdv-next/vane.git
cd vane
pnpm install
pnpm build:sidecar                 # 打包到 internal/sidecar/dist
pnpm dev                           # 桌面窗口 + Vite（5173 端口）
```

只在浏览器中开发时，运行 `pnpm dev:web`，并在另一个终端启动 `go run . serve -no-auth`。Vite 会将 `/api` 代理至 `127.0.0.1:4311`。

```bash
pnpm typecheck
pnpm test:web                      # 前端 Vitest 单元测试
pnpm test:props                    # JS 属性测试
go test ./...                      # 包含 Node.js sidecar 的 Agent 目录集成测试
pnpm build:web && go build ./...   # 构建嵌入式前端并编译 Go 包
pnpm build                        # 安装包输出到 build/<os>-<arch>/
```

| 路径 | 用途 |
| --- | --- |
| `main.go` | `vane` 和 `vane serve` 的入口 |
| `internal/host/` | 会话、存储、sidecar 生命周期、Host API 和 HTTP 服务 |
| `sidecar/src/main.ts` | ACP 协议桥接与 Agent 适配 |
| `web/src/` | 使用 Antdv Next 和 Antdv X 的 Vue 前端 |
| `internal/webdist/` | 嵌入二进制的前端构建产物 |

## 参与贡献

欢迎提交问题、功能建议、文档改进和 Pull Request。反馈问题时，请附上系统、Vane 版本、使用的 Agent 和复现步骤。[GitHub Issues](https://github.com/antdv-next/vane/issues)

提交 PR 时，请 Fork 仓库并从 `main` 创建分支。构建 sidecar 后运行 `pnpm typecheck` 和 `go test ./...`。ACP 实现放在 `sidecar/`，界面通过 Host API 发出请求。[开发约定](AGENTS.md)

## 致谢

- 提供 Vue 界面组件的 [Antdv Next](https://github.com/antdv-next/antdv-next) 和 [Antdv X](https://github.com/antdv-next/x)。
- 提供桌面运行时和打包工具的 [mygo](https://github.com/egoist/mygo)。
- 为 Agent 会话提供开放协议的 [ACP](https://agentclientprotocol.com)。

## 许可证

[MIT](LICENSE) © 2026 Antdv Next Team
