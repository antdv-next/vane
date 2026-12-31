# Changelog

## 0.1.11

### English

- **Dark mode switching performance**: collapsed `App.vue`'s nested `ConfigProvider` / `XProvider` / `XProProvider` into a single provider with cached `antdThemeFor` and a stable `cssVar` key; suppressed full-page CSS transitions across two animation frames when toggling theme or background mode and moved acrylic glow colors to CSS variables; added optimistic `setTheme()` switching with out-of-order rollback protection and skipped unnecessary `refreshAgents()` calls on non-agent settings saves.
- **Zero-re-render code blocks & deferred offscreen theme sync**: switched Shiki code blocks to dual-theme CSS variable output without per-block CSS-in-JS subscriptions (zero re-tokenization or re-rendering on theme switches); changed `BotAvatar` / `bloubPoster` to viewport-driven on-demand capture with low-concurrency frame scheduling, and deferred theme sync for hidden `BotPlayground`, `Terminal`, and `CodeEditor` panes until visible.

### 简体中文

- **暗黑模式切换性能优化**：将 `App.vue` 三层嵌套的 `ConfigProvider` / `XProvider` / `XProProvider` 合并为单层，缓存 `antdThemeFor` 并固定 `cssVar` key；切换主题与背景模式时按两帧临时抑制全页 CSS transition，并将亚克力光斑颜色改为 CSS 变量；新增 `setTheme()` 乐观切换与防乱序回滚，`saveSettings` 在未变更 agent 相关配置时跳过 `refreshAgents()`。
- **代码块零重渲染与离屏组件延迟同步主题**：Shiki 代码块改为双主题 CSS 变量输出并移除逐块 CSS-in-JS 订阅，切换明暗主题时零重分词、零重渲染；`BotAvatar` / `bloubPoster` 改为视口按需捕获与低并发帧调度，`BotPlayground`、`Terminal` 与 `CodeEditor` 在隐藏状态下延迟同步主题。

## 0.1.10

### English

- **Collaboration Space sub-agent folding & left-chat / right-board split**: persisted `source` and `dispatchedBy` provenance on `SpaceIndexItem` so internally dispatched or handed-off sub-agent runs fold cleanly into status pills beneath the parent Leader turn (clicking any item opens the member inspect dialog scrolled to that `runId`, with a menu toggle to expand full sub-agent streams); swapped split-screen layout to put Group Chat on the left and the `BOARD.md` Task Board on the right with right-anchored drag resizing and matching `Chat | Split | Board` topbar controls.
- **View switching & long-transcript performance**: kept active stage views, up to 4 recent `ChatView` panes, and split panes alive via `content-visibility: hidden` + `inert` to avoid DOM/ProseMirror teardown; switched static `BotAvatar` rendering to shared poster caching with on-demand WebGL; eliminated forced reflows in `SpaceTranscriptScroller` and `SpaceCollapsibleText`, added `WeakMap`/rAF batching and lazy `CodeBlock` / `ToolTrace` / `Trajectory` work, deduplicated `openSpace` summary reads, and cached short-TTL `gitInfo` / `listSkills` / `workspaceTree` lookups.
- **Runtime Overview stop button polish**: extracted a reusable `StopIcon` component (solid circle with centered rounded-square cutout), unified flex center alignment across space session, member, and single-chat stop buttons, and added matching `aria-label` attributes for accessibility.
- **Dependency updates**: bumped frontend dependencies (`antdv-next` 1.9.0, `vite` 8.4.6, etc.) and Go crypto/compression dependencies.

### 简体中文

- **协作空间子任务折叠与左会话右任务板分屏**：在 `SpaceIndexItem` 持久化 `source` / `dispatchedBy` 来源信息，默认将超管内部派发与转交的子任务流水折叠进父回合状态条（点击可直达成员检查弹窗并定位对应 `runId`，仍可随时切换展开完整子任务流水）；将分屏视图调整为左侧群聊会话、右侧 `BOARD.md` 任务板，同步更新顶栏「群聊 | 分屏 | 任务板」顺序与右侧宽度拖拽计算。
- **页面切换与长会话渲染性能优化**：主舞台、最近 4 个 `ChatView` 与分屏面板通过 `content-visibility: hidden` + `inert` 保活以消除重复销毁重建；静态 `BotAvatar` 改用共享海报缓存按需挂载 WebGL；消除 `SpaceTranscriptScroller` / `SpaceCollapsibleText` 强制回流并增加 `WeakMap` 派生缓存、`CodeBlock` 邻近高亮、`ToolTrace` 与 `Trajectory` 懒构建、`openSpace` 去重读盘及工作区短 TTL 缓存。
- **运行总览停止按钮样式与无障碍优化**：抽取可复用 `StopIcon` 组件（实心圆包居中圆角方孔），统一分组头、成员行与单会话行停止按钮的 flex 居中布局，并补齐对应的 `aria-label`。
- **依赖升级**：升级前端依赖（`antdv-next` 1.9.0、`vite` 8.4.6 等）及 Go 加密与压缩相关依赖。

## 0.1.9

### English

- **Context usage ring restoration & Qoder fallback**: restored the circular context-usage indicator at the bottom-right of the chat composer across both historical replays and live turns by hydrating persisted `turn_end.usage` in the transcript reducer and Go host (clearing stale usage on session reset), adding a local session-log fallback (`context_usage_ratio` / `contextWindow`) in the sidecar and host for Qoder sessions that do not emit ACP `usage_update` notifications, and pinning the indicator on the right so narrow panes shrink path/branch chips instead of clipping it.
- **Sidebar spinning tool activity ring**: replaced the running conversation status badge with a spinning tool activity ring around the active tool icon for clearer live feedback.
- **Refined Space default Lead prompt**: improved the default Collaboration Space Lead persona to clearly separate internal task-dispatch instructions from user-facing group chat responses.

### 简体中文

- **恢复上下文容量圆环显示与 Qoder 兜底**：在 `transcript.ts` 与 Go 宿主打开/重连会话时从落盘的 `turn_end.usage` 自动还原上下文用量（会话无法恢复重置时自动清空），为不推送 ACP `usage_update` 的 Qoder 补充了基于本地会话日志（`context_usage_ratio` / `contextWindow`）的实时与历史兜底读取；同时将 Sender 底部圆环固定靠右并允许左侧目录/分支优先省略收缩，避免窄屏或分栏裁切。
- **侧边栏运行中旋转工具环**：将侧边栏运行中徽标替换为围绕当前工具图标的旋转活动环，实时状态更直观。
- **优化协作空间默认超管设定**：细化协作空间默认超管的职责提示，区分对内调度指令与面向群聊的对外表达。

## 0.1.8

### English

- **Bloub 3D Bot avatars & smooth welcome playground**: migrated the Bot avatar engine from `@aora-bot/engine` to `@meowsora/bloub-core` and `@meowsora/bloub-vue` 3.0.0 with `bloub:shape=...` avatar specs (deterministically mapping legacy `aora:` / `dicebear:` seeds), reworked `BotAvatar` rendering, picker controls, and interactive materials/gestures, and added bounded concurrent poster rendering with sprite preloading in `BotPlayground` so mascots drop with real avatars instead of flat circle placeholders.
- **Inline local image preview in chat & smoother workspace animations**: rendered local images referenced by agents directly inside Markdown messages across desktop, Web, and remote sessions (with lightbox preview, path safety checks, and remote transfer), and reduced redundant chat reflow when opening or closing the right Workspace panel.
- **Collaboration Space `BOARD.md` task board redesign**: replaced stacked cards with a cleaner single-sheet responsive layout (dual-column on wide viewports, compact/narrow single-column on split panes), unified status terminology across UI and backend (`评审中` / `未解决问题` / `审批`), and reworked the approval and issue verification workflow with explicit remark inputs (Enter no longer submits accidentally), in-place resolved items with reopen support, expandable full details, and accurate sync prompts.
- **Sidebar circular status badges & space session actions**: redesigned normal conversation status pills into fixed-slot circular tool-aware icons (`terminal`, `file-pen-line`, `search`, spinning symmetric `loader`, `shield-alert`, `circle-alert`, `check`) that swap to `…` on hover without shifting titles; space session rows now stack active member avatars (up to 3 + `+N`, with pending/error/unseen indicators) and provide a hover/right-click menu for renaming, archiving/restoring, and deleting sessions.

### 简体中文

- **Bloub 3D Bot 头像引擎与欢迎页掉落预加载**：将 Bot 头像库从 `@aora-bot/engine` 迁移至 `@meowsora/bloub-core` 与 `@meowsora/bloub-vue` 3.0.0，采用 `bloub:shape=...` 头像规格（旧 `aora:` / `dicebear:` 按种子稳定映射），重写 `BotAvatar` 渲染、头像选择器与材质/手势交互；欢迎页 `BotPlayground` 改为有界并发生成 poster 并预加载解码后再掉落，避免先出现圆形兜底占位再中途换图。
- **消息内本地图片预览与工作区开合动画优化**：支持在桌面端、Web 与远程会话的 Markdown 消息中直接内联预览 Agent 引用的本地截图（含安全路径校验与远程读取），并优化右侧工作区展开/收起时的动画表现，减少聊天区重复排版。
- **协作空间 `BOARD.md` 任务板布局与审批交互重做**：改为单面板自适应扁平排版（宽屏双列、分栏/窄栏单列），统一前后端状态文案口径（任务「评审中」、顶部「未解决问题」、统一「审批」）；重构审批与问题复核交互，提供显性批复意见入口（输入框按 Enter 不再误提交）、已处理项原地保留并支持重新审批与详情展开，修复底部同步提示误触发。
- **侧边栏圆形状态徽标与空间会话操作菜单**：普通会话状态胶囊改为固定宽度的工具感知圆形徽标（执行命令、编辑、搜索、对称旋转连接中、待确认、出错、后台完成未读），hover 切换为 `…` 菜单且标题不位移；空间会话行右侧展示进行中成员头像叠放（最多 3 个 + `+N`，保留待确认/出错/新回复状态提示），并新增省略号与右键菜单支持重命名、归档/恢复与删除会话。

## 0.1.7

### English

- **Simplified queue panel for running turns**: removed the mid-turn "steer now" entry points and the separate pending-steer card from the composer queue panel; the queue now only shows regular queued messages with immediate interrupt-and-send, edit, and delete actions (backend `pendingSteer` state and Steer APIs remain unchanged).
- **Includes unpublished 0.1.6**: 0.1.6 was never published (its release build was cancelled before macOS completed), so updating from 0.1.5 to 0.1.7 also delivers the External Agent Gateway (`vane mcp` / `vane agent`), chat tabs bar, Runtime Overview panel, `BOARD.md` task board, model retention & dev/prod data isolation, and IME Enter fixes listed under 0.1.6 below.

### 简体中文

- **精简运行中队列面板**：移除输入框队列面板里的中途「立即引导」入口和单独的「引导中」挂起状态卡片，队列只保留普通排队消息及「立即打断并发送 / 编辑 / 删除」操作（后端 `pendingSteer` 状态与 Steer API 保持不变）。
- **包含未发布的 0.1.6 全部内容**：0.1.6 因发布构建在 macOS 完成前被取消而未正式发布，从 0.1.5 升级到 0.1.7 将一并获得下方 0.1.6 列出的外部 Agent 接入网关（`vane mcp` / `vane agent`）、顶部会话标签栏、运行总览面板、`BOARD.md` 任务板、首条消息模型保持与开发版数据隔离、输入法回车修复等全部更新。

## 0.1.6

### English

- **External Agent Gateway (`vane mcp` & `vane agent` CLI)**: external agents can now submit tasks to your Vane over an end-to-end encrypted, host-key-pinned `agent` connection and poll/wait for results, approve or reject ACP permission prompts (passthrough `allow_once`/`reject_once` or `auto`), cancel tasks, and resume with context from prior tasks. Ships a stdio MCP server (`vane mcp` with 6 task tools) and a scriptable CLI (`vane agent submit/get/wait/cancel/respond/list`, `--json`) using `VANE_URL` / `--url`, `VANE_HOST_PUB_KEY` / `--host-pub-key`, and a `0600` `--token-file` or `VANE_TOKEN`. Tokens are issued only in desktop Settings › Agent Access (hashed on disk, shown once), governed by root/agent allowlists, concurrency/rate limits and tamper-detected policy files, and fully isolated from human remote-control sessions (disabled in headless `serve`).
- **Chat tabs bar & Runtime Overview panel**: added a unified top tab bar in chat/bot mode with click/keyboard switching, drag-to-reorder, double-click rename, middle-click close, and a context menu (close others/right, new chat), persisted per local/remote machine, consolidating chat header actions into the bar and moving context usage to a ring + percentage indicator beside the composer. Added a **Runtime Overview** tool in the right Workspace panel (opened from the workspace new-tab menu instead of the top bar) showing running sessions, sub-agents and parallel workers with trajectory jump links, managed process trees with CPU/memory/listening ports, and one-click port open or safe process termination.
- **Space `BOARD.md` task board & Windows folder navigation**: promoted per-session `BOARD.md` in collaboration spaces to a first-class board with five structured sections (Goals & Scope, Tasks `T1…`, Decisions `D1…`, Risks `V1…`, Acceptance `A1…`) while preserving custom Markdown sections, backed by `space_board_get` / `space_board_update` MCP tools, serialised atomic writes with version-conflict checks, approval-tamper guardrails, real-time push and disk-edit sync. The directory picker on Windows now supports parent-directory breadcrumbs, drive roots and a "This PC" drive list.
- **Model retention, solid background default, `scratch` isolation & dev/prod separation**: fixed model selection on a conversation's first message being lost or reverting by reconciling `SetConfig` state synchronously and pushing metadata updates; default background is now clean solid (gradient/acrylic remains optional in Settings); sessions with no bound directory or a missing directory no longer persist the internal `scratch` path into `Meta.Cwd`, `recentDirs` or pinned/hidden project lists (existing `scratch` entries are cleaned on load); desktop dev builds now default to isolated `Vane-dev` data/cache directories (`Vane (Dev)`) so dev and release builds can run side by side; improved mid-turn steer queue state sync, turn-boundary steer summaries, and explicit interrupt controls for queued messages and pending steers.
- **IME Enter reliability, first-message latency & Settings copy polish**: handled composer send shortcuts in the capture phase with an improved post-IME-composition guard so Enter right after Chinese IME commit is no longer dropped, and removed the ~500ms delay when sending the first message of a new conversation; streamlined Settings titles/subtitles (moving secondary explanations into tooltips) and fixed inaccurate or unlocalized labels (send shortcut, file preview, Relay buttons and status tags, Tailscale address display, and the "Revoke All" button reference).

### 简体中文

- **外部 Agent 接入网关（`vane mcp` 与 `vane agent` CLI）**：外部 Agent 现在可以通过端到端加密、绑定主机公钥的独立 `agent` 通道向本机 Vane 派发任务，查询/等待结果，对 ACP 权限请求进行审批（默认透传 `allow_once` / `reject_once`，或 `auto`），取消任务，以及引用上一任务摘要续跑。新增 stdio MCP Server（`vane mcp`，提供 6 个任务工具）和支持 `--json` 输出的 CLI（`vane agent submit/get/wait/cancel/respond/list`），通过 `VANE_URL` / `--url`、`VANE_HOST_PUB_KEY` / `--host-pub-key` 与 `0600` 权限的 `--token-file`（或 `VANE_TOKEN`）连接。Token 仅能在桌面端「设置 › Agent 接入」由机主签发（磁盘只存哈希、明文仅展示一次），受目录与 Agent 白名单、并发/频率上限及防篡改策略文件约束，并与人类远程控制会话完全隔离（纯 `serve` 模式强制关闭）。
- **顶部会话标签页栏与运行总览面板**：单聊 / Bot 模式新增统一顶部标签页栏，支持点击与键盘切换、拖拽排序、双击重命名、中键关闭、右键菜单（关闭其他/右侧、新建对话）并按本机/远程机器隔离持久化；原聊天页头操作收敛至标签栏，上下文用量移至输入框旁的圆环与百分比指示。右侧工作区新增「运行总览」工具页（改为从工作区新建标签菜单打开，不再占用顶栏入口），集中展示运行中会话、子 Agent 与并行 Worker（可跳转调用轨迹定位）、受管子进程树（CPU/内存/监听端口）并支持一键打开端口或安全终止进程。
- **协作空间 `BOARD.md` 任务板与 Windows 目录导航**：将每个空间会话的 `BOARD.md` 升级为一等公民任务板，固定「目标与范围 / 任务与进度（`T1…`）/ 待审批与拍板（`D1…`）/ 问题与待复核（`V1…`）/ 验收与收尾清单（`A1…`）」五大区块并无损保留自定义章节，配套 `space_board_get` / `space_board_update` MCP 工具、串行原子写与版本冲突校验、审批防篡改护栏、实时推送与磁盘直改同步。Windows 目录选择弹窗支持按上级目录面包屑回退、返回盘符根目录及进入「此电脑」卷列表。
- **首条消息保持所选模型、默认纯色背景、`scratch` 隔离与开发版数据隔离**：修复会话首条消息所选模型丢失或被重置的问题（`SetConfig` 同步对账并推送最新元数据）；默认背景改为纯净纯色（仍可在设置中切换弥散渐变）；未绑定目录或目录已不存在的会话不再把内部 `scratch` 写入 `Meta.Cwd`、`recentDirs` 及置顶/隐藏项目列表（启动时自动清理历史残留）；桌面开发版默认使用独立的 `Vane-dev` 数据与缓存目录（显示为 `Vane (Dev)`），可与正式版同时运行互不抢锁；完善中途引导（steer）实时状态同步、回合边界引导摘要与排队项/待注入引导的显式打断入口。
- **输入法回车可靠性、首条消息延迟与设置文案打磨**：在捕获阶段处理输入框发送快捷键并加固中文输入法上屏后的保护逻辑，解决输入法刚上屏按 Enter 偶发丢失的问题，同时消除新会话发送首条消息约 500ms 的延迟；精简设置弹窗各级标题与说明文案（次要解释收进悬停提示），修正发送快捷键、文件预览、Relay 按钮与状态标签、Tailscale 地址展示、「全部吊销」按钮引用等不准确或未本地化的文案。

## 0.1.5

### English

- **Collaboration Space per-session workspace isolation & two-tier memory**: isolated each space session's workspace/outputs under `sessions/<sessionId>/workspace` with its own session-level `MEMORY.md` separate from the space-level summary `MEMORY.md`, upgraded the Workspace panel to switch cleanly across workspace, session files, and space metadata (hiding internal session storage dirs), exposed non-empty pre-upgrade `<space>/workspace` artifacts in agent context/rules, and aligned relative/absolute link resolution across session workspaces and legacy space workspaces.
- **Bot scheduler multi-instance safety, Refresh reload & Windows lock/migration fixes**: synced `schedules.json` from disk before writes to prevent stale instances from clobbering disabled jobs, cleared migrated legacy `Bot.Schedule` fields from `settings.json`, added `schedules.json` hot-reloading to `API.Refresh()`, kept copied legacy migration sources intact until migration completes (preventing data loss on resume), and fixed reading lock-file PIDs on Windows while byte 0 is exclusively locked.
- **Composer IME, Enter send, caret auto-scroll & Call Trajectory folding**: fixed macOS WKWebView Chinese IME deleting a preceding committed character when backspacing the final composing letter, eliminated dropped/delayed Enter sends right after IME commit or attachment-only input by synchronously flushing ProseMirror DOM and replacing the 100ms blind IME cooldown with a single-use post-composition guard, auto-scrolled the slot-mode composer to follow the caret past `maxRows`, and changed Call Trajectory's bulk "Fold Turns / Fold Sub-calls" buttons to toggle sets so individual rows can be expanded freely afterward.

### 简体中文

- **协作空间按会话隔离工作区与双层记忆**：每个协作空间会话拥有独立的 `sessions/<sessionId>/workspace` 工作区与专属 `MEMORY.md`，与空间总记忆明确分层；右侧文件面板升级为「会话工作区 / 会话资料 / 空间资料」三视角并隐藏内部存储目录，升级老空间时自动在上下文与规则中提示非空旧 `workspace/` 产物路径，历史消息链接与绑定空间的会话草稿链接均可准确打开。
- **定时任务防覆盖、Refresh 热重载与 Windows 迁移/锁文件修复**：`scheduleStore` 写盘前自动同步磁盘防止多实例覆盖已关闭的任务开关，迁移完成后清理 `settings.json` 中的遗留 `Bot.Schedule`，`Refresh()` 支持热重载 `schedules.json` 并推送状态变更；旧数据目录复制回退迁移改为整体完成后再清理源目录避免续迁丢数据，并修复 Windows 锁文件首字节被独占锁定时无法读取 PID 的问题。
- **输入框中文 IME / Enter 发送 / 滚动跟随与调用轨迹折叠修复**：修复 macOS 中文输入法删掉最后一个拼音字母时误删前面已输入字符的问题；用一次性尾随保护替代 100ms 盲窗并在发送前同步 flush ProseMirror DOM，解决「Enter 发送」偶发发不出或延迟以及纯附件回车无效的问题；输入框超过最大行数后光标自动跟随滚动；调用轨迹顶部「折叠轮次 / 折叠子调用」改为集合批量切换，全部折叠后支持任意展开单条或一键全部展开。

## 0.1.4

### English

- **Windows legacy migration & lock resilience**: fixed startup failures when migrating legacy `x-chat` data directories (`Access is denied.` on `bots` / subdirectories) by retrying transient Windows locks and falling back to safe recursive copy + best-effort cleanup (clearing read-only attributes and handling non-developer-mode symlinks); added bounded wait-and-retry on `x-chat.lock` / `vane.lock` so in-app update relaunches and concurrent launches no longer fail immediately, skipped locking `legacyData` on cache-only retries, acquired `vane.lock` in desktop mode (released before `Relaunch()`), and added Windows transient-lock retry to atomic file replacement (`renameReplace`).
- **Transfer session preview polish & CLI resume commands**: fixed missing modal padding in the Import/Export session preview dialog, separated tool calls into compact chips and `<thinking>` / `<think>` / `thought_delta` blocks into collapsible native `<details>` sections, rendered assistant replies as Markdown via `TextBlock`, and added a sticky one-click copyable CLI resume command bar (with working-directory `cd` and reveal-file button) for Claude Code, CodeBuddy, Qoder, Command Code, Pi, Oh My Pi, Codex, OpenCode, Gemini CLI, and Grok.
- **Workspace image preview pan & wheel zoom**: upgraded the right-panel image/SVG preview to a 2D pan-and-zoom canvas supporting pointer drag panning with viewport bounds, direct cursor-anchored mouse-wheel / pinch zooming (`5%`–`1200%`) starting from the true fitted scale, double-click zoom/reset, and one-click view reset.

### 简体中文

- **Windows 旧数据迁移与文件锁加固**：修复 Windows 升级启动时迁移旧 `x-chat` 目录（如 `bots`）报 `Access is denied.` 导致无法启动的问题，支持瞬时锁退避重试并自动回退为安全递归复制与尽力清理（含只读属性清理与符号链接权限回退）；为 `x-chat.lock` / `vane.lock` 增加 3 秒轮询等待避免更新重启（`Relaunch`）或并发启动误报占用，仅缓存待迁移时不再阻断启动，桌面端补齐 `vane.lock` 并在退出重拉前释放，同时为原子写文件替换增加 Windows 杀软扫描重试。
- **导入导出会话预览优化与 Resume 命令**：修复会话预览弹窗贴边无内边距的问题；将工具操作改为紧凑标签、将 `<thinking>` / `<think>` 与 `thought_delta` 拆分为原生可折叠思考块，并用 Markdown 渲染助手正文；顶部新增固定「Resume 命令」栏，自动生成带工作目录切换的终端恢复命令（覆盖 Claude Code、CodeBuddy、Qoder、Command Code、Pi、Oh My Pi、Codex、OpenCode、Gemini CLI、Grok），支持一键复制与定位会话文件。
- **右侧面板图片预览拖拽与滚轮缩放**：将工作区右侧图片/SVG 预览升级为自由平移缩放画布，支持左键/中键任意拖动看图（带边界保护）、直接滚轮/触控板捏合以鼠标位置为锚点平滑缩放（`5%`–`1200%`）、基于真实适应比例缩放以及双击快速切换/复原。

## 0.1.3

### English

- **Rail jump & scroll blank-screen fixes**: fixed blank white viewports when clicking rail items (especially the last item) across the Collaboration Space feed, Bot detail modal, Chat feed, and Call Trajectory panel; stabilized virtual scroller jump settling, integer spacer rounding, and viewport-coverage checks; avoided macOS WKWebView smooth-scroll tile-drop blanking, scrollport `backdrop-filter` layers, and `TurnView` `content-visibility: auto` paint skips.
- **Collaboration Space message delivery & queued visibility**: prevented streaming shard cursors from skipping newly pushed user messages via a `pendingSeqs` resume floor and rebuilt index summaries on summary-only resume responses; tracked `messageId`, `triggerMessageId`, and cancellation metadata so queued or cancelled user messages stay out of the feed until a member starts them; preserved and merged queued metadata across partial summary updates.
- **Sidebar status dot alignment**: fixed misaligned running/status dots before space session rows by switching `@keyframes xc-pulse` to CSS individual `scale` and centering dots cleanly with `inset-y-0 my-auto`.

### 简体中文

- **Rail 跳转与滚动白屏修复**：修复协作空间主列表、Bot 执行详情弹窗、单聊列表及调用轨迹面板点击侧边 Rail（尤其是最后一项）时出现白屏的问题；加固虚拟滚动跳转收敛、spacer 整数取整与视口覆盖兜底，并在 macOS WKWebView 下禁用会丢块的原生平滑滚动、补齐 `isolation: isolate`、移除滚动内容区的 `backdrop-filter` 与 `TurnView` 的 `content-visibility: auto`。
- **协作空间消息防吞与排队可见性**：新增 `pendingSeqs` 游标回退避免流式分片跳过新发出的用户消息，修复仅返回 summary 时未刷新 `state.index` 及部分合并丢失 metadata 的问题；补齐 `messageId`、`triggerMessageId` 与取消关联元数据，确保排队中或启动前已取消的消息不会提前混入消息流。
- **侧栏运行中状态点对齐**：将 `@keyframes xc-pulse` 改为独立 CSS `scale` 属性避免覆盖位移，并将协作空间活跃/归档会话行的状态点改为 `inset-y-0 my-auto` 精确垂直居中（同时修复无效的 `top-[50%_-_3px]`）。

## 0.1.2

### English

- **Call-trajectory panel**: added a right-side call-trajectory panel for chats that projects both live ACP events and native agent session logs (Claude Code, Codex, Qoder, Pi, Oh My Pi, CodeBuddy, Command Code, DSH, Grok, OpenCode) into Turn and Record rows, with source/search/time-range filtering, sub-call folding, and a record detail inspector.
- **Space parallel instances & fan-out**: one member can now run parallel instances with spawn and context handoff, fan out same-member tasks, recycle idle instances, and group instances in the panel; added member-scoped interrupts, explicit send strategies, simplified dispatch capsules with click-to-jump, a standalone red stop tag, sidebar status dots, and faster session switching.
- **Fixes & polish**: fixed sidecar notification deadlock and stale batch loops, dismissable failed chat/space notifications, toast stacking, tool-trace failure notes/alignment/scroll fade and expanded-chain height, sidebar refresh and external disk reload, workspace file-tree directory misclassification, transfer initial-load state, legacy data migration recovery, model-probe caching/prewarm, thought options after model switch, and sidebar empty state, attachment previews, and custom logo color.

### 简体中文

- **调用轨迹面板**：在对话右侧新增「调用轨迹」面板，将实时 ACP 事件与各 Agent 原生会话日志（Claude Code、Codex、Qoder、Pi、Oh My Pi、CodeBuddy、Command Code、DSH、Grok、OpenCode）统一投影为 Turn 与 Record 列表，支持来源/关键词/时间范围筛选、子调用折叠与单条记录详情查看。
- **协作空间并行实例与派发**：支持同一成员并行运行实例（含派生与上下文交接）、同成员任务扇出、空闲实例回收与面板分组展示；新增按目标成员限定的中断、显式发送策略、更精简的派发胶囊与点击跳转回复、独立红色停止标签、侧边栏会话状态点，并优化切换会话时的渲染性能。
- **修复与打磨**：修复 sidecar 通知死锁与过期批次循环、失败通知无法关闭、通知堆叠、工具轨迹失败提示/图标对齐/滚动渐隐与展开操作链高度、侧边栏刷新与从磁盘重载、工作区文件树目录误判、迁移初始加载状态、旧数据目录迁移恢复、模型探测缓存与预热、切换模型后思考选项丢失，以及侧边栏空状态、附件预览与自定义 Logo 颜色等问题。

## 0.1.1

### English

- **Completed desktop Vane branding**: updated remaining user-visible `x-chat` labels to **Vane**, including the Windows/Linux system tray tooltip & quit menu, main and floating code editor window titles, macOS application menu, OS notification fallback title, remote webhook notifications, and file/serve UI copy (local storage paths and `.xchat` migration compatibility remain unchanged).
- **Improved self-hosted Relay connection stability**: added host-initiated 20s bidirectional keepalive pings (with server `pong` replies in both `vane relay` and Cloudflare Relay) and TCP KeepAlive to prevent reverse-proxy/NAT idle disconnects, generation-guarded `relayLoop` lifecycle with cancellable dials to stop stale reconnect races, explicit `replaced` notices with backoff when duplicate device identities collide, and surfaced disconnect diagnostics in Settings › Remote Control.
- **Fixed Settings modal width jump on Import & Export**: kept the Settings dialog dimensions uniform across all tabs and refined the Import & Export split rail widths so switching tabs no longer resizes the modal.

### 简体中文

- **补全桌面端 Vane 品牌文案**：修复 Windows 系统托盘悬停提示（ToolTip）与右键菜单仍显示 `x-chat` 的问题，并同步将主窗口标题、浮动代码编辑器标题、macOS 应用菜单、系统通知兜底标题、远程 Webhook 通知及 `serve`/配对/迁移对话框中的残留 `x-chat` 文案统一为 **Vane**（本地数据目录与 `.xchat` 迁移包兼容保持不变）。
- **提升自建 Relay 远程连接稳定性**：为桌面端新增 20 秒主动双向心跳（`vane relay` 与 Cloudflare Relay 同步响应 `pong`）及 TCP KeepAlive，避免经 Nginx / SLB / NAT 反代时因空闲超时反复断联；为 `relayLoop` 增加代次保护与可取消拨号消除旧协程互踢竞态，在重复设备指纹替换时明确下发 `replaced` 提示并退避，同时在「设置 › 远程控制」透出具体断联原因。
- **修复「导入与导出」导致设置弹窗尺寸跳变**：统一设置弹窗各标签页宽高并微调导入导出左侧栏与搜索框宽度，切换标签不再抖动变宽。

## 0.1.0

### English

- **Editable Space Super-Admin Prompt (`LEADER.md`)**: collaboration spaces now expose a per-space `LEADER.md` prompt editor with reset-to-default right inside Space Settings › Space Super-Admin (supporting both dedicated super-admin and member-leader modes, with lazy hash sync into live sessions), while keeping core dispatch protocol guardrails (`<dispatch>`, `space_wake`, self-dispatch protection, and working directory boundaries) protected by the host.
- **Windows `npx` ACP bridge stability & diagnostics**: `npx`-based ACP bridges (`claude-code`, `codex`, `pi`) are now installed into version-isolated Vane cache directories (`XCHAT_ACP_CACHE_DIR`) with per-package concurrency locking and launched directly via `node`, eliminating Windows `EPERM` cache corruption when an older `claude.exe` is still running, adding native binary health checks and `CLAUDE_CODE_EXECUTABLE` PATH fallback, cleaning up full sidecar process trees on forced exit, and preserving JSON-RPC `error.data.details` through `withStderrContext`.
- **Dropped legacy `x-chat.exe` Windows launcher compatibility**: removed the temporary `dualexe` post-processing step from the Windows release pipeline so `vane-*-windows-amd64.tar.gz` ships only `Vane.exe` and restores native Windows delta updates with smaller downloads. Users still launching the legacy `x-chat.exe` should switch once via `vane-setup-*.exe` or the latest `install.ps1` (all local settings, bots, spaces, and conversations under `~/.config/x-chat` are preserved).
- **Dependencies, site & branding polish**: refreshed in-range npm dependencies, updated remaining site/package/PR template links to `antdv-next/vane`, and updated Settings › About's legacy launcher banner to reflect the end of `x-chat.exe` self-update support.

### 简体中文

- **协作空间支持编辑超管 Prompt（`LEADER.md`）**：在「空间设置 › 空间超管」中开放独立可编辑的超管设定与调度策略（含恢复默认），支持新建/编辑与增量懒同步，同时兼容「空间专属超管」与「指定已有成员」模式；底层派发协议护栏（`<dispatch>`、`space_wake`、禁止自派发及目录边界）仍由宿主兜底，且精简了每轮唤醒前缀以避免覆盖自定义设定。
- **修复 Windows 下 `npx` 缓存撞锁损坏、进程树残留与错误详情丢失**：将 `claude-code` / `codex` / `pi` 等 `npx` ACP 桥接包改为安装到 Vane 托管的版本隔离目录（`XCHAT_ACP_CACHE_DIR`）并直接由 `node` 启动，避免多会话并发或后台更新撞锁 `claude.exe` 导致 `EPERM` 写坏全局 `_npx` 缓存；补齐平台原生二进制健康检查、`CLAUDE_CODE_EXECUTABLE` 自动回退、sidecar 整棵进程树清理，并修复 `withStderrContext` 吞掉 JSON-RPC `error.data.details` 导致界面只显示 `Internal error` 的问题。
- **移除旧版 `x-chat.exe` Windows 启动器兼容**：清理发布流水线中的临时 `dualexe` 双可执行文件后处理，Windows 更新包不再携带冗余的 `x-chat.exe`，重新启用 Windows 增量更新（delta）并大幅减小下载体积。仍在通过旧 `x-chat.exe` 启动的 Windows 用户，请一次性通过最新版 `vane-setup-*.exe` 或 `install.ps1` 切换到 `Vane.exe`（`~/.config/x-chat` 下的配置、Bot、协作空间与历史对话全部保留）。
- **依赖与站点收尾**：刷新范围内的 npm 依赖，将站点、包元数据与 PR 模板中残留的 `antdv-next/x-chat` 链接统一更新为 `antdv-next/vane`，并更新「设置 › 关于」中的旧启动器迁移提示文案。

## 0.0.24

### English

- Fixed the Windows self-update loop introduced by the 0.0.23 rebrand: the update feed, About repository links, and default remote pairing Web Console URL (`https://antdv-next.github.io/vane/app`) now point directly to the renamed repository instead of relying on redirects from `antdv-next/x-chat`.
- Added a release guard (`scripts/check-app-name.mjs`, run in CI and before publishing) that fails the build if the app name — and therefore the Windows executable name — ever changes without an explicit migration, so a future rebrand cannot silently break in-app updates again.
- **Windows users who saw the same update prompt repeat after 0.0.23 are now upgraded automatically.** The 0.0.23 archive renamed `x-chat.exe` to `Vane.exe`, and mygo's updater keeps the name of the *running* executable, so installs upgraded through the app kept launching the old `x-chat.exe`. The 0.0.24 update archive carries both `Vane.exe` and `x-chat.exe`, so whichever launcher a user is running is replaced and everyone reaches 0.0.24. Settings › About now warns installs still launched from `x-chat.exe` to switch to the `Vane.exe` launcher via the installer; a future major release may drop the legacy launcher.

### 简体中文

- 修复 0.0.23 品牌升级引入的 Windows 自更新死循环：更新源、关于页仓库链接与默认远程配对工作台地址（`https://antdv-next.github.io/vane/app`）现在直接指向改名后的仓库，不再依赖旧仓库 `antdv-next/x-chat` 的跳转。
- 新增发版守卫(`scripts/check-app-name.mjs`,在 CI 和发布前运行):一旦应用名称(也就是 Windows 可执行文件名)在没有明确迁移方案的情况下被改动,构建即失败,避免未来再次因改名破坏应用内更新。
- **在 0.0.23 后反复看到同一更新提示的 Windows 用户,现在会自动升级。** 0.0.23 安装包把 `x-chat.exe` 改名为 `Vane.exe`,而 mygo 更新器会保留「正在运行的可执行文件」的名字,因此通过应用内更新升级的安装仍会启动旧的 `x-chat.exe`。0.0.24 的更新包同时携带 `Vane.exe` 与 `x-chat.exe`,无论用户当前用哪个启动器都会被替换,所有用户都能升级到 0.0.24。「设置 › 关于」现在会提醒仍从 `x-chat.exe` 启动的安装改用 `Vane.exe` 启动器,后续大版本可能移除旧启动器的支持。

## 0.0.23

### English

- Rebrand to **Vane**: refreshed the desktop app branding, monochrome-ready logo mark, and bilingual landing page, and unified the Space working directory selector with the Chat directory picker interaction.
- Native local Agent session import & export: redesigned Settings › Import & Export into a left-right master-detail layout. Directly scan, preview, and import native local sessions from **Claude Code, Codex, Pi, Oh My Pi, CodeBuddy, Qoder, Command Code, OpenCode, Gemini CLI, Grok, and Antigravity** (with optional target-Agent override and working directory mapping), or export Vane conversations directly into native **Claude Code, Codex, Pi, Oh My Pi, CodeBuddy, Qoder, and Command Code** sessions with copyable resume commands alongside portable `.xchat` migration packages.
- Space reliability & worker isolation: added per-worker Git worktree isolation with file/task claims, merge, and cleanup; multi-bot arbitration, wake coalescing/debounce, duplicate output guardrails, persistent Space runtime state with restart recovery, and a sliding message navigation rail.
- Steer, push replay & storage durability: added non-destructive turn/tool-boundary steer separated from hard interrupts, global push sequence replay (`afterSeq`) with idempotency keys for `Send` / `SendSpace` / `InterruptSpace`, and an atomic cross-entity transaction journal with startup consistency checks.
- UI & Bot polish: restored Bot avatar pointer, poke, and antics interactions, refined Sender inputs, inline skill chips, folder badges, and collapsible long message blocks.

### 简体中文

- 品牌升级为 **Vane**：焕新桌面端品牌、可换色纯色 Logo 标识与双语落地页，并将协作空间的工作目录选择交互与普通对话统一。
- 本机多 Agent 原生会话导入与导出：重构「设置 › 导入与导出」为左侧 Agent 栏 + 右侧记录列表的左右分栏布局。支持直接扫描、预览并导入 **Claude Code、Codex、Pi、Oh My Pi、CodeBuddy、Qoder、Command Code、OpenCode、Gemini CLI、Grok、Antigravity** 共 11 个本机 Agent 的原生历史会话（支持切换目标 Agent 与工作目录映射）；支持直接导出回 **Claude Code、Codex、Pi、Oh My Pi、CodeBuddy、Qoder、Command Code** 原生会话并一键复制恢复命令，同时完整保留 `.xchat` 跨设备迁移包。
- 协作空间隔离与稳定性：新增成员级 Git Worktree 隔离、文件/任务认领（claim）、合并与清理；加入多 Bot 仲裁、唤醒防抖合并、重复输出防护、协作空间运行态持久化与重启恢复，以及右侧滑动消息导轨。
- 无损引导、推送补发与存储一致性：新增不中断当前上下文的回合/工具边界引导（steer），引入全局推送序列号与断线重放（`afterSeq`）、核心发送/打断接口幂等键，以及跨实体原子事务日志与启动一致性校验。
- 界面与 Bot 交互打磨：恢复 Bot 头像交互/戳一戳与趣味动画，优化输入框、行内技能芯片、目录徽标及长消息折叠体验。

## 0.0.22

### English

- Ephemeral side chat (btw): added an in-memory side chat tab for conversations whose agent advertises ACP `session/fork`. It forks the parent's full session in an isolated agent process with built-in tools disabled / permission requests auto-denied, never writes to disk or the sidebar, and tears down forked agent sessions when closed, recycled, or exiting.
- Workspace panel & notifications: moved Notification Center into the unified right-hand workspace tab strip, and folded docked file previews into a resizable split pane inside the Files tab instead of spawning separate top-level file tabs.
- Space member Agent overrides: collaboration spaces can now override each member Bot's underlying Agent alongside model and thinking effort without modifying the Bot's global config, automatically resetting incompatible sessions and reporting the effective Agent on approval cards.
- AI Bot playground & avatars: added an interactive physics mascot playground to the AI Bot welcome screen, optically centered avatar viewBoxes with richer tool-aware state feedback and one-shot flourishes, and removed redundant avatar chrome across lists and dialogs.
- Scheduled tasks & About: simplified Bot scheduled tasks by removing the per-schedule `PermissionPolicy` override and changing the default notification policy from `on_error` to `always`; added official repository and issue links to Settings › About.
- Chinese copy consistency: unified Chinese UI, prompt, and documentation wording from 「项目」 to 「工作目录」.

### 简体中文

- 临时旁聊（btw）：为支持 ACP `session/fork` 的 Agent 新增内存级「旁聊」标签页。基于主对话的完整会话在独立 Agent 进程中 fork 问答，禁掉内置工具并自动拒绝权限请求，不落盘、不进入侧边栏，并在关闭标签、回收配置或退出应用时自动清理临时会话。
- 工作区面板与通知中心：通知中心并入右侧统一标签栏；内嵌文件预览改为在「文件」标签页内分栏展示并支持拖拽调整文件树宽度，不再单独占用顶层标签。
- 协作空间成员独立覆盖 Agent：支持按协作空间为每个成员 Bot 独立覆盖底层 Agent、模型与深度思考档位，不影响 Bot 本体配置；切换 Agent 时自动清理不兼容的旧会话，审批卡片同步展示实际生效的 Agent。
- AI Bot 互动欢迎页与头像动效：AI Bot 欢迎页新增可拖拽抛掷的物理互动 Playground；优化 Bot 头像视觉居中裁剪与更丰富的工具状态/反馈动效，并精简了各处的头像外框。
- 定时任务与关于页：简化 Bot 定时任务权限策略（移除任务级 `PermissionPolicy`，默认通知策略由 `on_error` 调整为 `always`）；设置 › 关于新增官方仓库与问题反馈入口。
- 中文文案统一：将界面、提示词与文档中的「项目」表述统一为「工作目录」。

## 0.0.21

### English

- Landing page art direction & motion: refined the obsidian palette, added a flowing-light layer, a liquid-silk Hero shader and a finale WebGL shader, switched the nav to Apple-style glass pills, and re-laid the page on a strict 4/8px spacing grid with wider margins, wrap fixes, and tightened bilingual copy.
- Screenshots: recaptured every landing-page and README image at 2× Retina as pixel-exact lossless WebP (`site/assets/*-real.webp`) with matching PNGs under `docs/screenshots/`.
- Workspace panel: the right-hand panel now guarantees at least one visible tab — and a visible active tab — in every navigation mode, so a restored or foreign-mode tab list can no longer leave it blank (`workspaceTabs.ensureVisibleTabForMode`).
- Sidebar: the notification bell moved out of the avatar footer into the list toolbar next to 搜索, keeping 通知中心 reachable from the chat, Bot, and Space panels alike.
- Docs: dropped the remaining acp-hub references from the landing page and both READMEs.

### 简体中文

- 落地页视觉与动效：统一 obsidian 配色，新增流光层、Hero 液丝着色器与收尾 WebGL 着色器，顶部导航改为 Apple 风格玻璃胶囊，整页重排到严格的 4/8px 间距栅格，放宽边距、修复换行并精简中英文案。
- 截图重制：落地页与 README 的全部截图按 2× Retina 重新采集，导出为像素级无损 WebP（`site/assets/*-real.webp`）与配套的 `docs/screenshots/` PNG。
- 工作区面板：右侧面板在任意导航模式下都保证至少存在一个可见标签、且当前激活标签可见，避免历史恢复或跨模式残留的标签让面板一片空白（`workspaceTabs.ensureVisibleTabForMode`）。
- 侧边栏：通知铃铛从底部头像区移到列表工具栏的「搜索」旁，普通对话 / AI Bot / 协作空间三种模式下都能打开通知中心。
- 文档：清理落地页与中英文 README 中残留的 acp-hub 描述。

## 0.0.20

### English

- Landing page & Pages routing: added a zero-build bilingual Swiss-editorial landing page under `site/` published at the GitHub Pages root (`https://antdv-next.github.io/x-chat/`), with a top-nav link to the hosted Web Console at `/app/` and pre-paint redirects for legacy `?pair=`, `?data=`, `?host=`, and `?conv=` links.
- Remote pairing default URL: updated the default hosted pairing & webhook base URL to `https://antdv-next.github.io/x-chat/app` in the Go host (`defaultRemoteWebAppURL`) and surfaced the default address in 设置 › 远程控制.
- Screenshots & README: refreshed `docs/screenshots/` and both READMEs with real v0.0.19 captures featuring official provider icons, inline diffs, the unified permission approval deck, and the three-column workspace.

### 简体中文

- 项目落地页与 Pages 路由：新增零构建中英双语极简落地页（`site/`）并发布至 GitHub Pages 根路径（`https://antdv-next.github.io/x-chat/`），原远程工作台迁至 `/app/` 子路径，落地页顶部提供「远程工作台」入口，并兼容自动跳转旧版 `?pair=` / `?data=` / `?host=` / `?conv=` 链接。
- 远程配对默认地址：Go 端默认托管地址（`defaultRemoteWebAppURL`）与 设置 › 远程控制 均更新指向 `https://antdv-next.github.io/x-chat/app`。
- 截图与 README 刷新：将 `docs/screenshots/` 与中英文 README 的截图全部更新为带官方 Agent 图标、行级 Diff、一体化权限审批条与三栏代码工作区的实机高清截图。

## 0.0.19

### English

- Terminal settings: 设置 › 终端 now controls the terminal font family (with curated Nerd Font presets), font size, line height, cursor style and blink, scrollback and default shell, with a live preview and clamped numeric inputs.
- Send shortcut: pick Enter, ⇧ Shift + Enter or ⌘/Ctrl + Enter as the send key in 设置 › 通用; both the chat and space composers follow it, and the composer hint updates.
- Sidebar: conversations are always grouped by project — the time-based grouping switch is gone — and section heads plus project folder heads stack while scrolling, so the active folder stays pinned above its chats.
- Operation chain: the running shimmer now sweeps left to right, and failed rows are highlighted instead of reading like ordinary rows.
- Toasts: once more than two message toasts are queued, bursts collapse into a layered stack instead of filling the screen.
- Fixes: typing uppercase letters in the terminal on Windows WebView2 no longer inserts them twice; terminal settings number inputs no longer show native spin buttons.

### 简体中文

- 终端设置：设置 › 终端 现在可以调整终端字体（内置常用 Nerd Font 预设）、字号、行高、光标样式与闪烁、回滚行数与默认 Shell，带实时预览，数值输入自动收敛到合法区间。
- 发送快捷键：在 设置 › 通用 中可选择 Enter、⇧ Shift + Enter 或 ⌘/Ctrl + Enter 发送；聊天与协作空间的输入框都遵循该设置，输入框提示同步更新。
- 侧栏：会话始终按项目分组，移除按时间分组的开关；滚动时分组标题与项目文件夹标题依次吸顶堆叠，当前文件夹固定在其会话上方。
- 操作链条：进行中的扫光改为自左向右，失败行会被高亮，不再与普通行混同。
- 轻提示：超过两条消息提示排队时折叠成层叠堆，不再铺满屏幕。
- 修复：Windows WebView2 下终端输入大写字母不再重复上屏；终端设置中的数字输入不再显示原生步进按钮。

## 0.0.18

### English

- Fixes: a turn's action row (copy, retry and friends) now only appears while hovering the agent bubble, not the user bubble; the operation chain summary stays folded by default even during a live turn, and only opens when clicked.

### 简体中文

- 修复：回合操作行（复制、重试等）只在悬浮 agent 气泡时出现，悬浮用户气泡不再带出；操作链摘要即使在回合进行中也默认折叠，仅在点击后展开。

## 0.0.17

### English

- Bot scheduled tasks: a persistent 1:N scheduler engine (`daily` / `every` / 5-field cron / one-shot) with IANA timezones and DST-safe next runs, sleep recovery, misfire policy, per-job timeout, overlap guard, consecutive-failure circuit-breaker, and session / notification policies. Unattended runs stay strictly bounded by the Bot's own permission setting and can deny-and-abort the moment a permission prompt appears.
- Bot workspace panel: a Bot's identity, engine, model and effort, permission policy, memory files and scheduled tasks now live in one right-hand panel instead of a modal, and a scheduled run is an ordinary conversation in the Bot's group — marked with a clock and a title format you can edit. The 管理全部 Bots dialog and its list mode are gone.
- Notification center: the three per-mode bell popovers became one persistent bell in the sidebar bottom bar, opening a right-side panel that lists Chat / Bot / Space alerts and lets you approve or reject a pending tool permission without first opening that session.
- Tray lifecycle: closing the main window keeps the host and the scheduler running and releases the webview; reopening from the tray, the Dock, a second launch or a notification click rebuilds the window with its old geometry. Permission requests that arrive while the window is closed raise a native OS notification.
- Remote control on your own domain: pairing links and approval deep links now follow the domain you configure — the field sits right beside the pairing QR and shows the origin of the live link — falling back to your Custom / Tailscale address and only then the hosted client. `-remote-webapp-url` and `X_CHAT_WEBAPP_URL` do the same headless, and the remote listener already serves the same page, so a reverse proxy needs no extra hosting.
- Settings and updates: agent inspection results arrive per agent, so a ready card can be updated while a slower package manager still works; each agent gets its own default startup model for normal chats; CodeBuddy can be switched between the China and International sites.
- Project picking: one dialog both lists added projects and browses for a new directory, projects added without chats appear in the sidebar, the history loading card waits 150ms so a fast read no longer flashes, and the thinking-process loader is a symmetric ring that stops wobbling.
- Fixes: the Bot and Space welcome pages scroll their directories in place, a step's trailing failure note reads a level below the sentence, and pinned folder heads stay opaque while hovered.

### 简体中文

- Bot 定时任务：全新的持久化 1:N 调度引擎（`daily` / `every` / 五位 cron / 一次性），支持 IANA 时区与跨夏令时的下次执行计算、休眠唤醒补算、错过策略、单任务超时、重入保护、连续失败熔断，以及会话与通知策略；无人值守执行严格受该 Bot 自身权限约束，遇到权限请求可立即拒绝并中止。
- Bot 工作区面板：Bot 的身份、引擎、模型与思考档位、权限策略、记忆文件与定时任务统一收进右侧常驻面板，不再散落在弹窗里；一次定时执行就是该 Bot 分组下一条普通对话，带时钟标记，标题格式可编辑。移除「管理全部 Bots」弹窗与其列表模式。
- 通知中心：原先三个模式各自的铃铛气泡合并为侧栏底栏的常驻铃铛，打开右侧面板即可一览 Chat / Bot / 协作空间的提醒，并直接批准或拒绝待处理的工具权限请求，无需先进入那个会话。
- 托盘生命周期：关闭主窗口后宿主进程与调度器继续运行并释放 webview 内存；从托盘、Dock、二次启动或通知点击重新打开时按原尺寸重建窗口；窗口关闭期间到来的权限请求会发出系统原生通知。
- 远程控制自有域名：配对链接与审批直达链接现在跟随你配置的域名——输入框就在配对二维码旁，并回显当前链接的实际域名；留空依次回落到「自定义 / Tailscale」地址、官方托管页面。无界面场景用 `-remote-webapp-url` 或 `X_CHAT_WEBAPP_URL` 指定；远程控制监听端口本身带着同一套页面，反代过去即可，无需另外托管。
- 设置与更新：Agent 检测结果按 Agent 逐个到达，慢的包管理器不再拖住已就绪的卡片；普通对话可为每个 Agent 单独设置默认启动模型；CodeBuddy 支持国内站 / 国际站切换。
- 项目选择：一个弹窗同时列出已添加项目与浏览新目录，尚无对话的项目也会出现在侧栏；历史加载卡片延迟 150ms 展示，快速读取不再闪一帧；思考过程的加载器改为对称圆环，不再抖动。
- 修复：Bot 与协作空间欢迎页改为目录区就地滚动；步骤末尾的失败说明在层级上低于主句；悬浮时置顶文件夹标题保持不透明。

## 0.0.16

### English

- Boot screen: the window now opens on the saved theme's solid colour instead of a white frame, with a self-drawing logo that draws itself in when the boot takes long enough to see it; a fast boot goes straight to the app with no flash.
- Sidebar project folders: folders can be pinned (they sort above the recently updated ones), removed (their chats fall back to 最近 instead of disappearing) and ordered by hand, with the order stored in settings. Section heads and folder heads stay stuck while scrolling, and the fork marker uses a local icon.
- Operation chain: the Chat timeline, the bots inspect dialog and the space feed now render through one shared row grammar, so state, colour and expand behaviour no longer drift apart.
- Models: the model an agent already reports as current is always selectable, even when the agent's own option list omits it; re-picking the active model no longer round-trips, and effort levels are hidden for models that cannot take one.
- Cancelled turns: a prompt sent right after cancelling is held until the agent has finished tearing the turn down, so it is answered instead of being dropped as cancelled.
- Bot and Space welcome cards are centred without a negative margin.

### 简体中文

- 启动页：窗口直接以已保存主题的纯色打开，不再出现白底；logo 会自己画出来，启动慢到看得见时播放动画，启动快则直接进入主界面，不再闪烁。
- 侧栏项目文件夹：支持置顶（排在最近更新之前）、移除（其下会话回落到「最近」而不是消失）与手动排序，顺序保存在设置里；分组标题与文件夹标题在滚动时保持吸顶，分叉标记换成本地图标。
- 操作链条：Chat 时间线、Bot 检查弹窗与协作空间动态统一走同一套行语法，状态、配色与展开行为不再各走各的。
- 模型：Agent 自己报告为当前的模型始终可选，即使 Agent 的选项列表里没有它；重复选择当前模型不再多发一次请求，不支持思考档位的模型不再显示档位选项。
- 取消回合：取消后立刻发送的提示会等 Agent 收尾结束再发出，不再被当作已取消而丢掉。
- Bot 与协作空间的欢迎卡片居中，不再依赖负外边距。

## 0.0.15

### English

- Sidebar rework: the chat sidebar now follows the tuned playground reference — **项目 / 最近** section heads with hover actions (one-way 全部收起, 添加项目, 新建对话), folder rows without counts, single-line conversation rows, and a collapse transition slow enough to read; Bot and Space group headers move the expand chevron to the trailing edge of the row.
- In-app notification rows: the bell lists notifications in the same shape as session rows — agent logo in Chat, Bot avatar in the Bot panel, leader avatar in Spaces — each with a status pill and a time column. The new **站内通知** setting (on by default) hides the bell when turned off.
- Archive views: Bot groups and Space sessions each got their own archive view, and rows whose Bot no longer exists are disabled instead of opening a dead conversation.
- Command menu: ⌘K / Ctrl+K opens a searchable command menu (recent sessions, actions such as 新对话 / 查看归档 / 打开设置 / 切换主题, and mode switches) instead of focusing the sidebar search box.
- Project selection: the composer's working-directory control is now a searchable project select listing recent directories with **不使用项目** and **添加项目**, backed by a new project dialog and folder browser; saved recent directories are normalized.
- Avatars: the local user avatar is available again from the sidebar (upload / replace / reset) and shown on user bubbles in Chat and Space, while agent bubbles show Bot avatars that follow working and failed states.
- Command Code agent: new agent preset (`command-code acp`) with updater entry, `COMMAND_CODE_API_KEY` login env import, icon, and managed-agent entry in Settings.

### 简体中文

- 侧栏重做：Chat 侧栏对齐调好的 playground 参考稿 —— **项目 / 最近** 分组标题带悬浮操作（单向「全部收起」、通过目录选择器「添加项目」、「新建对话」），文件夹行不再显示计数，对话行改为单行，并放慢展开/收起动画至可读；Bot 与协作空间分组标题的展开箭头移到行尾。
- 站内通知行：铃铛里的通知与会话行同构 —— Chat 中显示 Agent 图标，Bot 面板显示 Bot 头像，协作空间显示超管头像，并带状态胶囊（圆点）与时间列；新增 **站内通知** 设置（默认开启），关闭后不再显示铃铛。
- 归档视图：Bot 分组与协作空间会话各自新增归档视图，Bot 已被删除的行置灰禁用，不再打开无效会话。
- 命令菜单：⌘K / Ctrl+K 现在打开可搜索的命令菜单（最近会话、新对话 / 查看归档 / 打开设置 / 切换主题等操作以及模式切换），不再只是聚焦侧栏搜索框。
- 项目选择：输入框的工作目录控件改为可搜索的项目下拉，列出最近目录并提供 **不使用项目** 与 **添加项目**，底层换成新的项目弹窗与目录浏览器；保存的最近目录会做规范化。
- 头像：侧栏恢复本地用户头像（上传 / 更换 / 恢复默认），并在 Chat 与协作空间的用户气泡上展示；Agent 气泡展示 Bot 头像，并跟随工作中与失败状态。
- Command Code Agent：新增 Agent 预设（`command-code acp`），含更新器条目、`COMMAND_CODE_API_KEY` 登录环境变量导入、图标与设置中的托管 Agent 条目。

## 0.0.14

### English

- Thinking orb status indicator: upgraded `@antdv-next/x-pro` to 0.0.3 and surfaced its canvas-based `ThinkingOrb` in the process status rows of Chat turns and Space runs. The waiting phrase row, the collapsible timeline header, and the compact Space status row now share one orb that freezes on a static representative frame once a turn finishes.
- Activity-aware animation: the orb follows the current step, mapping search / read / fetch to `searching`, execute / edit / move / delete / mode switches to `working`, and reasoning or general phrases to `thinking`, switching in step with the status text.
- Unified status row styling: aligned the waiting row, the Think timeline header, and the Space compact status row to one typography and spacing scale (12.5px at weight 500, 20px line height, `ink-2`, 16px orb, 6px gap, symmetric 8px horizontal padding).
- Dependency refresh: `@antdv-next/x` 1.2.10 and `@antdv-next/x-markdown` 0.3.2.

### 简体中文

- 思维球状态指示：将 `@antdv-next/x-pro` 升级至 0.0.3，并在 Chat 轮次与协作空间运行的过程状态行中接入其基于 Canvas 的 `ThinkingOrb`。等待短语行、可折叠时间线头部与协作空间紧凑状态行共用同一颗思维球，回合结束后冻结在静态代表帧。
- 随活动切换动画：思维球跟随当前步骤，搜索 / 读取 / 抓取映射为 `searching`，执行 / 编辑 / 移动 / 删除 / 切换模式映射为 `working`，思考与通用短语映射为 `thinking`，并与状态文字同步切换。
- 状态行样式统一：等待行、Think 时间线头部与协作空间紧凑状态行统一为同一套排版（12.5px / 500 字重、20px 行高、`ink-2`、16px 思维球、6px 间距、左右对称 8px 内边距）。
- 依赖更新：`@antdv-next/x` 1.2.10、`@antdv-next/x-markdown` 0.3.2。

## 0.0.13

### English

- Browser-style multi-tab Workspace panel: replaced the fixed right-panel tab bar with a unified, scrollable multi-tab strip and a New Tab launcher featuring quick file search and tool cards (**Files**, **Changes**, **Terminal**, **Search**, and **Bot members** in Space mode). Docked code/preview files and independent terminal PTYs now open as flat top-level tabs without nested tab bars, terminals opened inside a Space inherit its bound working directory, closing the last tab automatically leaves a fresh New Tab, and a width expand/restore toggle is available on the header.
- Fork conversations from any finished reply: branch a chat up to any completed turn into a new conversation without touching the original, preserving agent, working directory, worktree, bot, and model settings; inject prior transcript context cleanly on the first child prompt, strip nested context blocks from bubbles and turn labels, and show localized sidebar markers (`分叉 ·`) plus a persistent jump-back divider (`分叉自 …`).
- Sidebar polish: stabilized scrollbar gutters across Chat, Bot, and Space lists so expanding or collapsing groups no longer causes horizontal layout jitter, refined **Expand all / Collapse** rows into compact centered plain-text controls, and unified the **Unlinked directory** group icon with regular folder groups.
- Pi sidecar & Space error visibility: collapsed `pi-acp`'s startup environment banner into a single muted notice instead of polluting the transcript, recovered provider errors from Pi's session files when turns end silently with `end_turn`, warned on silent empty turns from other agents with stderr tails, and surfaced agent errors directly in Space runs instead of masking them behind empty-turn retries.

### 简体中文

- 右侧工作区多标签页与启动页重构：将原先固定的工作区顶栏改为浏览器式可滚动多标签栏，新增带快速文件搜索与能力入口卡片（**文件 / 变更 / 终端 / 搜索**，协作空间下含**成员 Bot**）的新标签页；Docked 模式下的代码/预览文件与独立终端均提升为平级标签页（彻底消除多层嵌套标签），协作空间内新建终端默认落在绑定的项目工作目录，关闭全部标签后自动保留一个新标签页，并新增顶栏面板宽度一键展开/还原按钮。
- 支持从任意已完成回复分叉会话：可将对话截至任意正常完成的轮次复制到新会话而不改动原会话，保留 Agent、工作目录、worktree、Bot 与模型配置；子会话首轮自动注入历史上下文并在气泡与轮次标题中剥离多层注入标签，侧边栏展示「分叉 ·」标记并在分叉边界固定显示可回跳原会话的「分叉自 …」分隔条。
- 侧边栏体验细节打磨：固定预留普通对话、AI Bot 与协作空间列表的滚动条轨道，彻底消除分组展开/收起时的页面横向抖动；将「展开全部 / 收起」优化为紧凑且水平垂直居中的无图标细字号控件；「未关联目录」分组前缀图标与普通文件夹分组保持一致。
- Pi 适配器与协作空间错误透出：将 `pi-acp` 会话启动时的环境横幅折叠为单条提示通知，不再污染对话记录；在 Pi 静默返回空 `end_turn` 时从其会话文件恢复真实的模型报错，对其他 Agent 的静默空回复附带 stderr 尾部告警，并在协作空间运行中直接透出 Agent 错误而非被空轮次自动重试掩盖。

## 0.0.12

### English

- Windows absolute cwd handling: repaired drive-relative paths such as `D:dev\work\my-project` into absolute ones in the Go host and sidecar, canonicalized every stored or forwarded cwd, and healed bad persisted values when opening a conversation or resuming a Space, so agents no longer fail with `cwd must be an absolute path`; the folder picker now only returns absolute paths.
- Space working-directory consistency: stopped guessing drive roots or silently switching a bound Space to a different workspace, and kept migrated session directories aligned with their initial prompts and rosters.
- Chat and Space lifecycle races: kept history and session state consistent across concurrent sends, cancellation, deletion, and reconnects, and preserved per-agent defaults for new chats without mutating existing conversation, bot, or Space models.
- Space final-session replacement: deleting or archiving the last active Space session now provisions a fresh empty session instead of rejecting the action or falling back to archived history.
- Sidebar active-chat reveal: a selected chat beyond the six-item preview is revealed after search, reload, and grouping changes while intentional collapse is preserved.
- Remote pairing polish: repositioned the pairing approval toast and deduplicated the remote settings view.

### 简体中文

- Windows 绝对工作目录修复：在 Go 宿主与 sidecar 中把 `D:dev\work\my-project` 这类盘符相对路径修复为绝对路径，对所有存储或转发的 cwd 做规范化，并在打开会话或恢复协作空间时自动修复已落盘的错误值，agent 不再因 `cwd must be an absolute path` 失败；目录选择器也只回显绝对路径。
- 协作空间工作目录一致性：不再猜测盘符根目录，也不会静默把已绑定的协作空间切换到其他工作区，并保证迁移后的会话目录与初始提示词和成员名单保持一致。
- Chat 与协作空间生命周期竞态：在并发发送、取消、删除和重连过程中保持历史与会话状态一致，同时为新会话保留按 Agent 区分的默认设置，不再改写已有会话、Bot 或协作空间的模型。
- 协作空间最后会话替换：删除或归档最后一个活跃会话时自动创建新的空白会话，不再拒绝操作或回退到已归档历史。
- 侧栏活跃会话显示：搜索、重载和分组切换后，超出六条预览的当前会话会自动显示，同时保留用户手动收起的状态。
- 远程配对体验优化：调整配对审批提示位置并去掉远程设置页的重复视图。

## 0.0.11

### English

- Space interrupt & steer, dispatch approval gate, and queue controls: kept the Stop button persistent while typing with double-click force-kill and a 2.5s watchdog fallback, fixed members wedging in `connecting` on cancel, added one-click **Interrupt & Send** to abort wrong decisions/queues and steer immediately, added an optional **Require approval before dispatch** gate (per-task checkboxes to approve selected workers, reject, or reject with revision feedback), and surfaced a live queued-tasks deck with per-item **Steer** and **Cancel**.
- Space session-switch blank-screen fix: clamped virtual scroll offsets in `SpaceTranscriptScroller` and deferred follow-scroll to post-patch `nextTick` so shrinking row heights never collapse the rendered window to empty, guarded transient lookup misses in `SpaceView`, and preserved active sessions in the session LRU cache.
- Isolated Model & Thinking settings across Chat, Bots, and Spaces: separated Chat's preferred model/effort from Bots and Spaces, stopped single-conversation switches from overwriting cached Agent defaults, and added per-member Space overrides (`memberOverrides`) that follow the Bot by default or customize model/thinking independently without mutating the Bot or getting overwritten when the Bot is later edited.
- Space workspace isolation & project binding: separated each Space's effective working directory (`workspaceDir`) from its metadata directory (`SOUL.md`, `MEMORY.md`, `ROSTER.md`, `sessions`), with quick project directory binding (`SetSpaceCwd`) and safe session reset on directory switches.
- Performance, stability & dependencies: subsetted Iconify packs at build time, optimized streaming/push hot paths, hardened sidecar and remote lifecycle handling, stripped drifted XML close tags in `<dispatch>` parsing, and upgraded core dependencies (`mygo` 0.11.1, Vite, Vitest 5, Shiki, antdv-next, xterm, esbuild).

### 简体中文

- 协作空间打断纠偏、派发审批闸门与排队可视化：运行或排队期间常驻停止按钮并支持二次点击强制终止与 2.5 秒超时兜底，修复成员在 `connecting` 阶段取消卡死的问题；新增一键**「打断并发送」**立刻中止错误决策与队列并转向新指示；新增可选的**「派发前需我确认」**审批开关（支持逐条勾选批准执行、直接驳回或附带意见驳回重做）；在输入框上方可视化展示排队任务，支持单条**「插队」**与**「取消」**。
- 修复多协作空间/会话切换白屏：在虚拟滚动器 `SpaceTranscriptScroller` 中对 `scrollTop` 做上界钳制并将跟随滚底延后至 DOM 更新后，彻底解决行高收缩导致渲染窗口坍缩为空白的问题；补齐 `SpaceView` 切换过渡帧判空并修复活跃会话缓存淘汰。
- Chat、Bot 与协作空间模型及思考强度彻底独立：普通 Chat 的模型与思考偏好不再影响 Bot 与协作空间，单会话切换不再污染全局 Agent 默认缓存；协作空间成员支持**「跟随 Bot 设置」**或**「本空间自定义」**（模型与思考强度独立生效），空间内调整不回写 Bot 本体，后续修改 Bot 也不会覆盖空间自定义。
- 协作空间独立工作区与项目目录绑定：将协作空间工作目录（`workspaceDir`）与元数据目录（`SOUL.md`、`MEMORY.md`、`ROSTER.md`、`sessions`）分离，默认使用独立 `workspace/` 目录，并支持快捷绑定/切换外部项目目录。
- 性能优化与依赖升级：构建期裁剪 Iconify 图标子集、优化流式渲染与推送热路径、加固 sidecar 与远程控制生命周期、兼容模型输出的异常 XML 派发闭合标签，并升级核心依赖（`mygo` 0.11.1、Vite、Vitest 5、Shiki、antdv-next、xterm、esbuild）。

## 0.0.10

### English

- Narrower adaptive right workspace panel: keep the right panel compact (`300px` default, down to `220px`) on `Bot`, `Changes`, `Terminal`, and `Files` tabs until a file is actually opened in docked split mode (`520px` default, `180px` explorer column), and remove the redundant folder path from the panel header while keeping the collapse icon unchanged.
- Compact sidebar host switcher: simplified the remote machine switcher next to the user avatar into an icon-only `28×28` button matching the Settings and Theme controls, while preserving hover tooltips and remote connection indicators.
- Space Leader update notice & release CI fix: stopped emitting a spurious "成员更新：Lead 切换为 …" notice when only changing a dedicated Leader's underlying agent, model, or reasoning settings, and fixed the `spaceTranscript.test.ts` typecheck failure from `v0.0.9` (includes all `0.0.9` Space notification, self-dispatch guard, shimmer skeleton, and `space_dispatch` deduplication fixes).

### 简体中文

- 右侧工作区面板收窄与自适应布局：`Bot`、`变更`、`终端` 以及尚未打开文件的 `文件` 标签页默认使用紧凑宽度（默认 `300px`，最小可拖至 `220px`），仅在停靠模式实际打开文件时平滑展开分栏（默认 `520px`，文件树 `180px`）；移除顶部标题栏冗余目录路径并保持收起图标不变。
- 侧栏远程机器切换精简为纯图标按钮：头像旁的远程机器切换按钮不再展示机器名称，改为与「设置」「主题」一致的 `28×28` 图标按钮，保留悬停提示与远程连接状态指示。
- 协作空间超管配置与发布修复：修改独立超管的底层 Agent / 模型 / 思考强度配置时不再误发「成员更新：Lead 切换为 …」提示；修复 `v0.0.9` 的 `spaceTranscript.test.ts` 类型检查报错（本版本完整包含 `0.0.9` 的空间空闲通知、防自派发、骨架屏与 `space_dispatch` 去重修复）。

## 0.0.9

### English

- Space completion notifications & click-to-open: moved Space completion notifications to a host-emitted `space_done` push that fires only when the entire session settles to idle (no running/connecting bots, pending dispatch batches, `space_wake` handoffs, queued invokes, or empty-turn retries). Clicking a Space notification now restores minimized windows, preserves warm v2 shard caches without wiping them, hydrates visible rows immediately, and observes viewport resize so the transcript never opens blank.
- Space Leader self-dispatch guard: updated Leader rules and direct `@` mention prompts to prevent the Leader from dispatching tasks to itself, recognized dedicated-agent Leader self-dispatches cleanly instead of misreporting them as non-members, and eliminated duplicate dispatch warnings.
- Space transcript polish: replaced repetitive centered loading text with message-shaped shimmer skeletons (bot, user, and notice variants), deduplicated late `space_dispatch` events, fixed navigation rail preview overflow, reply jump/highlight, and mention popover actions, and removed the redundant bottom running strip and source badge.

### 简体中文

- 协作空间完成通知与点击恢复：改为由后端在协作空间会话彻底空闲（无运行/连接中成员、无未完成派发批次、`space_wake` 移交、排队任务或空回复重试）时统一推送 `space_done`，避免协作中途提前发通知；点击通知时支持恢复最小化窗口、保留已缓存的 v2 分片并自动补拉可见消息，同时监听虚拟滚动视口尺寸恢复，彻底解决点击通知进入后页面空白的问题。
- 协作空间超管防自派发：补全超管协作规则与被直接 `@` 时的提示词引导，防止超管把任务派发给自己；同时在派发解析中正确识别独立超管自派发，不再误报「不是本空间成员」并消除重复警告。
- 协作空间交互与加载体验优化：将未加载分片时重复堆叠的「正在加载消息…」文字替换为按消息类型对齐的渐变骨架屏；修复迟到 `space_dispatch` 事件去重、右侧导航预览卡片溢出、回复跳转高亮与提及弹层交互，并移除冗余的底部运行条与来源徽标。

## 0.0.8

### English

- Space streaming stability: stabilized per-item segment IDs across sharded v2 transcript rebuilds and cached unchanged reduced items, preventing `<ToolTimeline>` and `<TextBlock>` from remounting on every streaming delta (eliminating rapid thinking-phrase flicker and repeated body fade-in flashing).
- Space scroll controls & navigation rail: moved the "Back to latest" button out of the virtual scroll flow with proper `!following` visibility so it centers cleanly without clipping or staying pinned at the bottom; replaced the interim Space rail capsule with a borderless, right-aligned navigation rail matching `MessageScroller` (distance-scaled ticks, scroll-spy active highlight, sliding single preview card, and scrollbar hiding/inset padding).
- Full dispatch & handoff task text: stopped hard-truncating `bot_run_start.task` to 140 single-line characters on the Go host and added frontend fallback to `space_dispatch` payloads so both new and historical dispatched tasks display their complete multi-line content in Bot inspection views and expanded task quotes.

### 简体中文

- 协作空间流式稳定性：为分片 v2 消息记录的 `reduceSpaceItem` 生成确定性段 ID，并对未变更的历史分片增加归约结果缓存，避免流式推送期间每帧卸载重建 `<ToolTimeline>` 与 `<TextBlock>`，彻底修复思考状态文案高频乱闪与正文输出反复淡入闪烁的问题。
- 协作空间滚底按钮与右侧导航轨：将「回到最新消息」按钮移出虚拟滚动文档流并补齐 `!following` 显隐判断，修复宽度拉满左移裁字与底端常驻问题；将临时胶囊样式的右侧导航替换为与单聊 `MessageScroller` 一致的无边框细刻度导轨（支持距离缩放、滚动高亮、悬停单例跟随预览卡以及桌面端滚动条隐藏与安全内边距）。
- 完整展示派发与移交任务内容：移除后端写入 `bot_run_start.task` 时的 140 字单行硬截断，保留完整文本与换行；前端同步兼容从 `space_dispatch` 关联还原原文，新旧历史派发任务在成员详情与「全文」展开中均不再被截断。

## 0.0.7

### English

- Zero-server E2EE remote control & multi-host switching: pair and control any x-chat host from desktop, mobile, or browser with end-to-end encryption (pure-JS E2EE fallback over LAN HTTP, direct/Tailscale HTTPS, Cloudflare Tunnel, or blind relay with cryptographic device-ID binding). Switch between local and multiple paired machines from the sidebar footer host switcher with live reachability probing, multi-route editing, and active remote status banners; headless Linux servers can enable remote mode and approve pairings interactively via `x-chat serve -remote -pair`.
- Unified single UI & mobile workbench: consolidated Desktop App, local `x-chat serve`, LAN remote listener, and GitHub Pages onto the single `web/` workbench (removing the separate `remote-web` bundle), with full mobile viewport adaptation for drawers, modals, iOS Safari input zoom prevention, and virtual keyboard resizing.
- Bot & Space model/thinking alignment: unified model flattening, provider disambiguation, and credit-tier badges across Chat, Bots, and Spaces; added thinking/reasoning effort (`thought_level`) configuration for Bots and Space Leaders, synced cached options with Chat, and applied them consistently on session connect.
- Space v2 storage & UI responsiveness: migrated Space transcripts to sharded, paged v2 storage with lazy artifact loading, normalized non-monotonic legacy compacted `seq` during migration, added bundle splitting and async skeleton screens, and fixed lazy-mounted dialog open watchers.

### 简体中文

- 零服务器端到端加密远程控制与多主机切换：支持通过桌面端、手机或浏览器配对并远程控制任意 x-chat 主机（支持纯 JS E2EE 局域网直连、Tailscale HTTPS、Cloudflare Tunnel 与带设备 ID 密码学防劫持绑定的盲中继）。侧边栏底部新增多主机切换器，支持实时连通性探测、多路由编辑与当前远程状态横幅；无桌面 Linux 服务器可通过 `x-chat serve -remote -pair` 开启远程模式并在终端交互式审批配对。
- 统一单一前端界面与移动端适配：桌面端、本地 `x-chat serve`、局域网远程监听与 GitHub Pages 全部统一为同一套 `web/` 工作台界面（移除独立的 `remote-web` 产物），并完成移动端视口下的抽屉、弹窗、iOS Safari 聚焦防自动缩放与虚拟键盘高度适配。
- Bot 与协作空间模型及思考档位对齐：Chat、Bot 与协作空间统一使用同一套模型展开、重名消歧与额度标签规则；为 Bot 与空间 Leader 补齐思考深度（`thought_level`）配置并与 Chat 共享缓存，在建立会话与切换设置时一致生效。
- 协作空间 v2 分片存储与界面流畅度：协作空间消息记录升级为分片分页的 v2 存储结构并按需懒加载产物，迁移时自动修复历史非单调 `seq`；新增前端分包与异步骨架屏，并修复懒加载弹窗首次打开时监听未立即触发的问题。

## 0.0.6

### English

- Space experience: refined markdown dispatch cards, interactive `@` mentions, and quote replies; fixed the space mention picker and non-image file uploads; upgraded the Bot execution detail modal with a `MessageScroller` navigation rail, hover previews, on-demand history pagination, and automatic scroll-follow pause while inspecting tool timelines.
- Composer & chat polish: slash skills now render as inline chips inside user message bubbles instead of raw `/skill` prefixes, and the slash-skills tray adds a manual refresh button plus automatic rescan on focus. Removed dashed connector lines between thinking steps, smoothed sidebar session hover transitions, refined space avatar stacks, and gave the desktop app icon a transparent background.
- Core engine performance & reliability: accelerated streaming transcript compaction (250×+ on long turns) and workspace content search (rarest-byte SIMD prefiltering, parallel workers, and sound directory exclusion pruning); preserved `commands_update` and `usage` pushed during session open; fixed edge-case bugs including UTF-8 case-fold slicing panics, live-vs-reload transcript parity, concurrent atomic file writes, space sequence monotonicity, multiline `^`/`$` regex search, model label disambiguation collisions, in-memory space digests, and sidecar session token cleanup.

### 简体中文

- 协作空间体验升级：优化 Markdown 派发卡片、交互式 `@` 提及与引用回复；修复空间提及选择器与非图片附件上传；为 Bot 执行详情弹窗补齐 `MessageScroller` 右侧导航轨、悬停预览、长历史分页展开以及操作工具时间线时暂停自动滚底。
- 输入区与对话细节：用户气泡中的 `/skill` 前缀改为与正文同行展示的技能芯片，斜杠技能面板新增手动刷新按钮并在聚焦时自动重新扫描；移除思考步骤间的虚线连接，优化侧边栏会话悬停过渡与空间头像堆叠，并为桌面应用图标改为透明底。
- 核心引擎性能与稳定性：大幅加速流式对话压缩（长回合提速 250×+）与工作区全文搜索（稀有字节 SIMD 预过滤、多核并发扫描与目录排除剪枝）；保留会话建立期间下发的 `commands_update` 与 `usage`；修复一批边界缺陷，包括 UTF-8 大小写展开切片越界崩溃、实时渲染与刷新重载一致性、并发原子写盘、空间消息 `seq` 单调性、正则 `^`/`$` 多行搜索、重名模型全局消歧、内存态空间摘要以及 sidecar 令牌/队列清理。

## 0.0.5

### English

- Grok Build: Grok's native ACP launch ships as a built-in agent, with its own icon and colour in the agent list and Settings, `grok update` plus mise / Homebrew / npm detection like every other agent, and login guidance that follows a custom launch command. Authentication failures are matched on real OAuth wording now, so a message that merely contains "author" no longer tells you to log in.
- Space handoffs: members pass work to each other through a `space_wake` tool instead of writing `@Leader` in their reply — the handoff carries the task, shows up as a handoff run in the space panel, and is checked against membership, self-wake, hop and chain budgets, cancellation, and the target's queue capacity before it is accepted. Typing `@` yourself routes exactly as before.
- Space transcript recovery: a Leader reply that only mentions `<dispatch>` keeps its body again. An unclosed dispatch block is recovered only when it is the last opening tag and its payload looks like JSON, and a raw payload no longer leaks into the message bubble.
- Chat polish: execution plans render as their own card at the top of a turn instead of being folded into the tool timeline, the duplicate changed-file chips at the end of a turn are gone (the turn diff card already lists them), the unlinked project group always sorts to the bottom of the sidebar, and the space composer's `@` completion follows the cursor.
- Markdown: `@antdv-next/x-markdown` 0.3.1.

### 简体中文

- Grok Build：Grok 原生 ACP 启动方式内置进 Agent 列表，带独立图标与配色，并可像其他 Agent 一样通过 `grok update`、mise、Homebrew 或 npm 检测与升级；登录指引会跟随自定义启动命令。认证失败改为按真实的 OAuth 措辞识别，仅包含 `author` 等无关词时不再误提示需要登录。
- 空间任务交接：空间成员改用 `space_wake` 工具把任务交给其他成员，不再靠回复正文里的 `@Leader`。交接会携带任务内容、在空间面板中以 handoff 运行记录展示，并在受理前校验成员身份、自唤醒、跳数与链路预算、取消状态以及目标队列容量；手动输入的 `@` 路由保持不变。
- 空间文本恢复：Leader 只是提到 `<dispatch>` 的回复不再被吞掉正文——仅在未闭合标签是最后一个开标签且内容形似 JSON 时才回收，原始 JSON 也不会再泄漏到消息气泡里。
- 对话界面细节：执行计划从工具调用时间线中抽出，独立成回合顶部的计划卡片；移除回合底部重复的变更文件标签（回合变更快照已展示）；侧边栏「未关联项目」分组固定排在最后；空间输入框的 `@` 补全改为跟随光标。
- Markdown：升级 `@antdv-next/x-markdown` 到 0.3.1。

## 0.0.4

### English

- Workspace & code viewing: files now open in a docked split-pane editor inside the right workspace panel by default (configurable between Docked and Floating/detached window in Settings → Preferences), with full-text workspace content search (`⇧⌘F`), a stable panel width across Files / Changes / Terminal tabs, and streamlined explorer & editor toolbars.
- Turn diff snapshots: each turn with file edits renders a compact collapsible changed-files summary card with file-type icons and line stats, opening into a closable multi-tab unified diff pane in the workspace Changes tab.
- Conversation titles & desktop polish: stored conversation titles are no longer hard-truncated with literal ellipses (legacy truncated auto-titles are automatically restored on startup), inline title editing expands cleanly across the top bar, Windows/Linux titlebars use crisp Lucide controls with maximized/restore state sync, and model-switch notices are refined.
- Agent & platform fixes: preserve ACP config switches that took effect before an RPC error, enforce Pi / Oh My Pi full-access mode consistently across chats and spaces, launch native `pi.exe` on Windows instead of the missing `pi.cmd` shim, and allow refreshing/retrying individual agent updates independently.

### 简体中文

- 工作区与文件预览：默认在右侧工作区面板以分栏内嵌方式打开多标签代码编辑器（支持在「设置 → 偏好」切换为浮层/独立窗口），新增工作区全文搜索（`⇧⌘F`），修复切换「文件 / 变更 / 终端」标签时面板宽度跳变问题，并精简了文件树与编辑器工具栏。
- 回合变更快照：包含文件修改的回合底部新增紧凑可折叠的变更文件摘要卡片（含文件类型图标与增删行数统计），点击可直接在工作区「变更」页签中以可关闭的多标签 Diff 视图查看改动快照。
- 对话标题与界面细节：不再在落盘对话标题时硬截断并写入字面量 `…`（启动时自动修复历史被截断的自动标题），顶栏双击重命名时自动放宽输入框宽度；桌面端窗口控制按钮升级为 Lucide 图标并同步最大化/还原状态，同时优化了模型切换分割提示。
- Agent 与跨平台修复：保留 RPC 报错前已实际生效的 ACP 配置切换；在对话与空间中统一遵循 Pi / Oh My Pi 的完全访问模式；修复 Windows 下 `pi-acp` 启动找不到 `pi.cmd` 的问题改为调用原生 `pi.exe`；支持单行独立刷新与重试失败的 Agent 更新。

## 0.0.3

### English

- Agent install & upgrade: installation and upgrade commands now stream live output (including carriage-return progress updates and the exact command being run) into a copyable log panel with elapsed time, an indeterminate progress bar, a 30-minute timeout, and a cancel button that cleanly terminates the full process tree on both Unix and Windows.
- Mid-conversation provider switching: regular chats can now switch to another ACP agent and model mid-conversation without losing continuity; the next message automatically carries a compact `<handoff-context>` summary of prior turns (collapsible in the UI), each turn retains the avatar and name of the agent that answered it, and failed turns can be retried directly after switching.

### 简体中文

- Agent 安装与更新：安装和更新统一接入实时流式日志（兼容 `\r` 进度刷新，首行显示实际执行命令，支持复制日志）、流动进度条与已用时计时、30 分钟超时保护，以及随时取消下载/更新并清理完整进程树（兼容 Unix 与 Windows，避免闪黑窗或进程残留）。
- 对话中切换供应商与模型：普通对话已放开中途切换其他 ACP Agent 与模型，不再局限于初始供应商；切换后下一条消息会自动携带近期对话与工具调用摘要（`<handoff-context>`，界面可折叠查看），历史回合保留当时回复的 Agent 图标与名称，失败回合也可切换供应商后直接重试。

## 0.0.2

### English

- Antigravity: the Google Antigravity CLI (`agy acp`) joins the agent list, with its own icon and colour, and is detected and upgraded through mise or Homebrew like the other agents.
- App updates: desktop builds check the GitHub releases once a day and offer to install a newer version; "Check for Updates…" in the app menu and the button in Settings → Preferences check on demand.
- Models: credit multipliers written without an `x` are parsed, and models that share a name are told apart by their provider.

### 简体中文

- Antigravity：Google Antigravity CLI（`agy acp`）加入 Agent 列表，带独立图标与配色，并可像其他 Agent 一样通过 mise 或 Homebrew 检测与升级。
- 应用更新：桌面版每天自动检查 GitHub Releases，发现新版本可直接安装；应用菜单的「Check for Updates…」与设置 → 偏好中的「检查更新」可手动触发。
- 模型：支持不带 `x` 的倍率写法，同名模型按供应商区分。

## 0.0.1

### English

- First release: every coding agent on your machine (Claude Code, Codex, OpenCode, Pi, Oh My Pi, and custom ACP agents) in one workbench.
- Conversations: plans, thinking, tool calls, diffs, and terminal output stream into the transcript; slash commands, image attachments, model and thinking-level switching, and permission modes (ask every time / auto-approve / full access).
- Resume and storage: conversations persist locally and resume through `session/load`; streaming deltas, tool updates, and permission results are compacted before saving.
- Workspace: create, rename, and delete files or folders from the file tree; CodeMirror 6 editor and terminal side by side; create Git worktrees, review changes, squash or merge, and clean up.
- Desktop and browser: the installers embed the frontend and the Node sidecar; `x-chat serve` opens the same UI in a browser on your LAN.

### 简体中文

- 首个版本：把所有本机编码 agent（Claude Code、Codex、OpenCode、Pi、Oh My Pi 与自定义 ACP agent）收进同一个工作台。
- 会话：计划、思考、工具调用、差异与终端输出实时流入对话；支持斜杠命令、图片附件、模型与思考等级切换，以及权限模式（每次询问 / 自动批准 / 完全访问）。
- 恢复与存储：对话本地持久化，支持 `session/load` 续接；流式增量、工具更新与权限结果落盘前压缩。
- 工作区：文件树右键新建 / 重命名 / 删除，CodeMirror 6 编辑器与终端并排；Git Worktree 的创建、查看变更、Squash / Merge 与清理。
- 桌面与浏览器：安装包内嵌前端与 Node sidecar；`x-chat serve` 用同一套 UI 在局域网浏览器中打开。
