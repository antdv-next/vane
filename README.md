<div align="center">
  <img src="docs/logo.svg" width="96" height="96" alt="Vane logo" />
  <h1>Vane</h1>
  <p><strong>A local-first multi-agent coding workbench — every step visible.</strong></p>
  <p><strong>English</strong> · <a href="./README.zh-CN.md">简体中文</a></p>
  <p>
    <a href="https://github.com/antdv-next/vane"><img src="https://img.shields.io/badge/GitHub-antdv--next%2Fvane-181717?logo=github" alt="Vane on GitHub" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/antdv-next/vane" alt="MIT License" /></a>
  </p>
  <p>
    <a href="#-features">Features</a> ·
    <a href="#-showcase">Showcase</a> ·
    <a href="#-quick-start">Quick Start</a> ·
    <a href="#architecture">Architecture</a> ·
    <a href="#-development">Development</a> ·
    <a href="#contributing">Contributing</a>
  </p>
</div>

**Vane** (formerly *Antdv Next X-Chat*) is a local-first desktop and web workbench for **Claude Code**, **Codex**, **Qoder**, **Antigravity**, **OpenCode**, **Grok Build**, **Command Code**, **Pi**, **Oh My Pi**, **CodeBuddy**, and custom coding agents — connecting to the agents already installed on your machine via the [Agent Client Protocol (ACP)](https://agentclientprotocol.com).

<p align="center">
  <a href="https://vane.antdv-next.com">
    <img src="docs/hero-en.png" alt="Vane — Every coding agent. Shipping in plain sight." width="96%" />
  </a>
</p>

## ✨ Features

<table>
  <tr>
    <td width="50%" valign="top">
      <h3>🧭 Project-Grouped Multi-Agent Sessions</h3>
      <p>Organize conversations by local repository and run multiple ACP agents side by side. Hot-switch agents mid-conversation, use slash commands, pick models and thinking levels, attach images, and resume saved threads via <code>session/load</code>.</p>
    </td>
    <td width="50%" valign="top">
      <h3>🔍 Transparent Execution Trace & Inline Diffs</h3>
      <p>Watch reasoning steps, execution plans, tool calls, terminal output, and line-level code diff snapshots stream directly into a structured, inspectable transcript.</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>🛡️ Real-Time Permission Controls</h3>
      <p>Approve or deny tool requests right above the composer as they arrive, or switch between <strong>Ask every time</strong>, <strong>Auto-approve</strong>, and <strong>Full access</strong> — synced live to the agent over ACP.</p>
    </td>
    <td width="50%" valign="top">
      <h3>🤖 Bots & Collaboration Spaces</h3>
      <p>Build reusable Bot personas backed by <code>SOUL.md</code> and <code>MEMORY.md</code>, and coordinate multi-bot Collaboration Spaces with <code>@</code> mentions, task dispatch, <code>space_wake</code> handoffs, and sharded/paged transcripts.</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <h3>🗂️ Built-In IDE Pane & Git Worktrees</h3>
      <p>Browse files with Catppuccin icons, search across the repo, edit in CodeMirror 6 (docked or detached window, <code>⌘S</code>/<code>Ctrl+S</code>), run an integrated terminal, and spin up isolated <strong>Git Worktrees</strong> with one-click merge, squash, or cleanup.</p>
    </td>
    <td width="50%" valign="top">
      <h3>🖥️ Desktop & Browser from One Binary</h3>
      <p>Ships with the Vue frontend and Node.js sidecar embedded in one Go binary. Reads your login shell environment even when opened from the Dock, and serves the same UI on your LAN via <code>x-chat serve</code>.</p>
    </td>
  </tr>
</table>

## 📸 Showcase

<sub><em>Real captures of Vane with demo data (the app UI is currently in Chinese).</em></sub>

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/trace-diff-dark.png" alt="Structured operation chain and inline code diff" width="100%" />
      <br />
      <sub><strong>Structured Operation Chain & Inline Diff</strong> — Every search, edit, test run, and diff line is auditable at a glance.</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/agent-picker-dark.png" alt="Agent and model picker, used to switch agents inside a running conversation" width="100%" />
      <br />
      <sub><strong>Mid-Conversation Agent Hot-Switch</strong> — Hand off between Claude Code, Codex, Qoder, and custom ACP agents from one picker.</sub>
    </td>
  </tr>
</table>

<details>
  <summary>More screenshots (Permission Prompt & Side-by-Side Workspace)</summary>
  <br />
  <table>
    <tr>
      <td width="50%" align="center">
        <img src="docs/screenshots/permission-dark.png" alt="Tool permission request above the composer in dark mode" width="100%" />
        <br />
        <sub><strong>Permission Controls</strong> — Inline tool approval above the composer.</sub>
      </td>
      <td width="50%" align="center">
        <img src="docs/screenshots/workspace-dark.png" alt="Sidebar, conversation, and CodeMirror 6 editor in the workspace" width="100%" />
        <br />
        <sub><strong>Integrated Workspace</strong> — Project sidebar, conversation, and CodeMirror 6 editor side by side.</sub>
      </td>
    </tr>
  </table>
</details>

## 📦 Quick start

Clone the repository and run `pnpm install`. Start the desktop app with `pnpm dev` or open the browser UI with `pnpm serve`.

To use the same UI in a browser, open the URL printed by `vane serve`:

```bash
vane serve                                          # localhost:4311, random token
vane serve -addr 0.0.0.0:4311 -token '<your-token>'  # listen on the LAN
vane serve -no-auth                                 # local development
vane serve -pair -remote-url https://mac.example.com  # E2EE remote pairing on your own domain
```

Pairing links and approval notifications open the hosted web console at `https://antdv-next.github.io/vane/app` (while `https://antdv-next.github.io/vane/` hosts the project landing page and redirects legacy `?pair=` / `?host=` links automatically). In **Custom / Tailscale** mode they follow your own address instead, and any domain you enter beside the pairing QR under **Settings → Remote Control** (or `-remote-webapp-url`, `X_CHAT_WEBAPP_URL`) wins outright — the app ships in the remote listener, so a reverse proxy to it needs no extra hosting.

## External agent access

The desktop app can let agents on other machines connect with a credential under **Settings → Agent 接入** (Agent access). Connections reuse the remote control listener and relay and are end-to-end encrypted. This version only supports connecting and checking credentials; running tasks will follow in a later version.

- Credentials can only be created on the desktop settings page. They are shown once and stored as a hash, and there is no command or HTTP endpoint for issuing them. `vane serve` does not support agent access and ignores the switch saved by the desktop app.
- By default whoever holds a credential answers a task's permission requests, so only give it to parties you trust. The allowed directories limit where a task starts; they are not an OS sandbox.
- Programs on this machine run as the same OS user as Vane and could rewrite its files. Vane never re-reads them while running, and turns access off until you confirm if they changed before a start, but it cannot fully prevent this.

## Git Worktrees

In a Git repository, enable **Worktree** from the new-chat composer to start on a separate branch or attach to an existing linked worktree. The conversation header opens Worktree management for reviewing changes, merging or squashing, and cleanup. Deleting a conversation leaves its worktree intact unless you explicitly select cleanup.

The workspace file tree supports right-click actions to create, rename, and delete files or folders.

## Architecture

```mermaid
flowchart LR
  UI["Vue 3 UI<br/>(Antdv Next + Antdv X)"] <-->|"Desktop: Host.*<br/>Web: HTTP + SSE"| Host["Go Host<br/>(mygo)"]
  Host <-->|"NDJSON over stdio"| Sidecar["Node.js Sidecar<br/>(ACP Bridge)"]
  Sidecar <-->|"ACP over stdio"| Agents["Local Coding Agents<br/>(Claude Code, Codex, Qoder, ...)"]
```

- **Go Host (`mygo`)** runs the desktop window, manages sessions and storage, serves HTTP/SSE, and supervises the Node.js sidecar.
- **Node.js Sidecar** is bundled into a single embedded `.mjs` file extracted to cache at runtime, handling ACP handshakes, session events, and permission requests while sharing one child process per agent.
- **Unified Transport & Reducer**: `web/src/api.ts` selects `Host.*` in desktop mode or `POST /api/call/<Method>` + `GET /api/push` (SSE) in `serve` mode, while `web/src/transcript.ts` replays saved and live events through the same reducer.

## Configuration and data

| Platform | Default Data Directory |
| --- | --- |
| **macOS** | `~/Library/Application Support/Vane` |
| **Linux** | `~/.config/Vane` |
| **Windows** | `%AppData%\Vane` |

Set `X_CHAT_DATA` to override the data directory. In `serve` mode, `X_CHAT_TOKEN` sets the access token unless `-token` or `-no-auth` overrides it.

- `settings.json` stores theme, send key, permission defaults, recent folders, default agent, the Node.js path, and built-in or custom agent commands, arguments, and environment variables. Edit these in Settings.
- `index.json` and `conversations/<id>.json` store local conversations. Writes are atomic and compact streaming deltas, tool updates, plans, and permission results before saving.

## 🛠 Development

Use Node.js 22.6 or later, the pnpm version in `package.json`, and the Go version in `go.mod`.

```bash
git clone https://github.com/antdv-next/vane.git
cd vane
pnpm install
pnpm build:sidecar                 # bundle into internal/sidecar/dist
pnpm dev                           # desktop window + Vite on port 5173
```

For browser-only development, run `pnpm dev:web` and start `go run . serve -no-auth` in another terminal. Vite proxies `/api` to `127.0.0.1:4311`.

```bash
pnpm typecheck
pnpm test:web                      # frontend Vitest unit tests
pnpm test:props                    # JS property-based tests
go test ./...                      # includes Node.js sidecar catalog integration
pnpm build:web && go build ./...   # build the embedded UI and compile Go packages
pnpm build                        # package installers under build/<os>-<arch>/
```

| Path | Purpose |
| --- | --- |
| `main.go` | Entry point for `vane` and `vane serve` |
| `internal/host/` | Sessions, persistence, sidecar lifecycle, Host API, and HTTP service |
| `sidecar/src/main.ts` | ACP protocol bridge and agent adapters |
| `web/src/` | Vue frontend built with Antdv Next and Antdv X |
| `internal/webdist/` | Embedded frontend build |

## Contributing

Bug reports, feature suggestions, documentation improvements, and pull requests are welcome. When reporting a bug, include your OS, Vane version, agent, and steps to reproduce it. [GitHub Issues](https://github.com/antdv-next/vane/issues)

For a pull request, fork the repository, create a branch from `main`, and run `pnpm typecheck` and `go test ./...` after building the sidecar. Keep the ACP implementation in `sidecar/` and send UI requests through the Host API. [Development guidelines](AGENTS.md)

## Acknowledgements

- The Vue components behind the interface. [Antdv Next](https://github.com/antdv-next/antdv-next) · [Antdv X](https://github.com/antdv-next/x)
- The desktop runtime and packaging tools. [mygo](https://github.com/egoist/mygo)
- The open protocol behind agent sessions. [ACP](https://agentclientprotocol.com)

## License

[MIT](LICENSE) © 2026 Antdv Next Team
