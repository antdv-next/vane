# RFC 0002: 运行总览面板（Overview Panel · 子 Agent · 进程可观测性）

- **状态**: Implemented (Phase 1 & 2)
- **日期**: 2026-12-26
- **相关 Issue**: #72
- **相关模块**: `patches/`, `sidecar/src/main.ts`, `internal/host/`, `web/src/workspaceTabs.ts`, `web/src/components/`

---

## 1. 背景与问题

随着 `x-chat` 引入协作空间（Space）并行 Worker（`<botID>~2` / `~3`）、旁聊（Btw）、定时任务（`ScheduledJob`）、内置 PTY 终端以及多会话并发，用户在工作台里同时推进多个 Agent 任务时，逐渐出现四个“盲区”：

1. **运行态分散，缺少统一入口**：单聊状态在侧栏、Space 成员和排队任务在 [SpaceBotList.vue](../../web/src/components/SpaceBotList.vue)、待审批请求在 [NotificationPanel.vue](../../web/src/components/NotificationPanel.vue)、调用细节在 [TrajectoryPanel.vue](../../web/src/components/TrajectoryPanel.vue)，跨会话切换查看成本高。
2. **单聊内部子 Agent 不可见**：Claude Code / Codex 等 Agent 在执行复杂任务时会内部拉起子 Agent（如 `Agent` / `Task` 工具调用），目前离线解析器 [builder.ts](../../packages/claude-trajectory/src/builder.ts) 已识别 `parentToolCallId` 与 `task/agent/subagent`，但实时对话流与右侧面板没有把正在运行的子 Agent 提升为可一眼看清的运行态节点。
3. **进程启动与后台服务不可见**：Agent 在执行命令时常会启动测试、构建、Dev Server 或 MCP Server 子进程；内置终端（`Host.terms`）与 Sidecar 缓存的常驻 Agent 进程（`adapters`）也缺乏可视化列表。用户不知道“后台还在跑什么进程、占了多少内存、监听了哪个端口、卡死时能不能直接杀掉”。
4. **缺少统一止损与跳转动作**：发现某个 Worker、子进程或后台任务卡住、需要审批或已经启动本地预览端口时，没有一处能直接 **定位会话 / 打开端口 / 停止回合 / 终止进程**。

**核心约束**：严格遵守仓库边界——ACP 协议细节留在 `sidecar/`，Go Host 只通过 NDJSON 与 sidecar 通信并负责本地进程观测，页面只通过 `Host.*` / `/api/call/*` 与 `Push` 交互；**高频进程遥测不得写入 `pushLog` 或落盘到对话存档**。

---

## 2. 目标与非目标

### 目标
- **原生融入右侧工作区**：以 [WorkspacePanel.vue](../../web/src/components/WorkspacePanel.vue) 全局单例 Tab（`overview`）作为主载体，配合一个轻量状态胶囊（Activity Pill）提供常驻全局态势感知。
- **双作用域视图**：支持在 **当前上下文（Current）** 与 **全局总览（Global）** 之间一键切换，既能紧盯当前会话的子 Agent / 子进程，也能统筹全部 Chat / Bot / Space / 终端 / 后台任务。
- **真实进程与端口可观测**：通过 `sidecar` 暴露 Agent Adapter PID，并由 Go Host 扫描受管根 PID（Sidecar 与内置终端）的 OS 进程树，展示真实子进程、资源占用、监听端口，并支持安全受限的进程终止。
- **可追溯的子 Agent 层级**：统一呈现 Space 并行 Worker、旁聊线程，以及单聊内运行中的子 Agent（`Agent`/`Task` 类调用与父子工具关联）。
- **零空闲开销**：进程树与端口采集仅在 Overview 面板打开时按需触发，关闭面板即停止。

### 非目标
- 不做系统级通用活动监视器（不扫描、不展示、更不允许终止本 Host 进程树之外的系统进程）。
- 不持久化历史 CPU / 内存监控曲线或时序数据库。
- Phase 1–2 不强制要求所有 Agent 实现 ACP `terminal/*` 客户端托管能力（作为远期可选演进）。
- 不为特定单一 Agent 编写硬编码私有协议解析进入 Go 层。

---

## 3. 架构概览

```text
+-------------------------------------------------------------------+
|  Web UI (Vue + antdv-next)                                        |
|  - 常驻 Activity Pill（运行数 / 待审批 / 进程数）                    |
|  - WorkspacePanel Tab: OverviewPanel.vue (Current | Global)       |
|                                                                   |
|    [语义运行态：来自 store / Push]       [进程遥测：按需轮询 2s]      |
|    lives / spaceMembers / queues /      api.runtimeOverview()     |
|    pendingPermissions / activeTools     api.killRuntimeProcess()  |
+-------------------+-----------------------------+-----------------+
                    | Push (既有实时事件)          | RPC (仅面板打开时)
                    v                             v
+-------------------------------------------------------------------+
|  Go Host (internal/host/)                                         |
|  - RuntimeOverview() 聚合：                                        |
|    1) Host.lives / btwByParent / spaceRuntimes / scheduler        |
|    2) Host.terms (内置 PTY 终端 PID / cwd / shell)                 |
|    3) Host.installs / Remote tunnel 状态                          |
|    4) Sidecar RPC `runtime_status` -> Adapter PID & sessionKeys   |
|    5) OS 进程树扫描器 (proc_inspect_unix/windows.go)               |
|       仅扫描 sidecar PID 与 terms PID 的后代树 + 监听端口           |
|  - KillRuntimeProcess(pid)：强校验 PID 归属本 Host 后代树后终止     |
+---------------------------------+---------------------------------+
                                  | NDJSON over stdio
                                  v
+-------------------------------------------------------------------+
|  Sidecar (sidecar/src/main.ts + acp-hub-core patch)               |
|  - AcpAgentConnection 暴露只读 `pid`                               |
|  - 新增 `runtime_status` RPC：返回 adapters/lives 元数据与映射      |
|  - 透传 tool_call 父子关联字段（如 parentToolCallId）               |
+-------------------------------------------------------------------+
```

---

## 4. 核心设计

### 4.1 面板形态、入口与作用域

- **载体**：在 [workspaceTabs.ts](../../web/src/workspaceTabs.ts) 注册新的 `SingletonPanelTabKind`：`"overview"`，在 `chat`、`bot`、`space` 三种 `navMode` 下均可见，并加入 `PERSISTABLE_KINDS` 与 [WorkspaceNewTab.vue](../../web/src/components/WorkspaceNewTab.vue) 的快捷启动卡片。
- **常驻入口（Activity Pill）**：在主区域右上角紧邻工作区面板按钮的位置展示紧凑的实时状态胶囊（例如 `2 运行中 · 1 待审批`），点击直接打开右侧 `WorkspacePanel` 并激活 `overview` Tab。
- **与通知面板的关系**：与现有 [NotificationPanel.vue](../../web/src/components/NotificationPanel.vue) **保持独立**——`notifications` 侧重历史已完成/未读消息流，`overview` 侧重当前实时运行态、子 Agent、进程与待介入操作。
- **作用域切换**：面板顶部提供 `Segmented` 控件：
  - **当前上下文（Current）**：仅展示当前激活的 Chat（含其 Btw 旁聊、内部子 Agent、关联进程与终端）或当前激活的 Space 会话（含 Leader、全部 Worker 实例、排队任务、关联进程与终端）。
  - **全局（Global）**：展示本 Host 下所有活跃/待处理的 Chat、Bot、Space、内置终端、后台任务与 Agent 运行时进程。

### 4.2 信息架构（四类分区）

面板自上而下分为四个可折叠分区，遵循“异常优先、活跃置顶、空闲收敛”的原则：

1. **待介入（Attention）**：有内容时置顶高亮，无内容时自动隐藏。
   - 聚合全局 `pendingPermissions`、`spacePendingDispatches` 以及近期错误/超时告警。
   - 支持直接批准/拒绝权限或一键跳转到对应会话；与 [NotificationPanel.vue](../../web/src/components/NotificationPanel.vue) 共用动作逻辑。
2. **活跃 Agent 与子 Agent（Agents & Subagents）**：树状结构展示执行体。
   - **Space 会话节点**：展开显示 `Leader`、各成员 Bot 及并行实例（`#1`、`#2`…）、Worktree 分支、排队任务数与当前执行步骤。
   - **单聊 / Bot 节点**：展开显示主 Agent、运行中的内部子 Agent（从实时 `tool_call` 中识别出的 `Agent`/`Task`/`subagent` 调用及其子工具计数）以及关联的 Btw 旁聊线程。
   - **快捷操作**：跳转定位、查看调用轨迹（切到 `trajectory` Tab）、停止单实例 / 停止当前回合。
3. **进程与终端（Processes & Terminals）**：
   - **工作子进程 / 本地服务**：按所属会话或 Agent 分组，显示命令摘要、PID、运行时长、CPU/内存占用；若探测到 `LISTEN` TCP 端口（如 `127.0.0.1:5173`），展示可点击打开的地址标签；提供受控的 **终止进程** 操作。
   - **内置终端**：列出 `Host.terms` 中存活的 PTY 终端（目录、Shell、前台子命令），点击切到对应终端 Tab，或直接关闭。
   - **底层运行时（默认折叠）**：显示 `sidecar` 主进程与当前存活的 ACP Agent 适配进程（`adapters` 缓存、绑定会话数、空闲状态），用于排查高内存或卡死，并支持手动回收空闲 Agent 进程。
4. **后台任务（Background Jobs）**：有活跃项时显示。
   - 正在运行的 `ScheduledJob`、Agent 安装/升级进度（`Host.installs`）、Remote 隧道（`cloudflared` / Relay）状态。

### 4.3 数据源分层与合并策略

Overview 面板刻意拆分“语义状态”和“系统遥测”两条路径，避免高频 OS 数据污染既有事件流：

- **语义运行态（Push 驱动，实时）**：会话状态、Space 成员/队列/派发、待审批权限、进行中的 `tool_call` 与 Plan 直接消费前端已有响应式 `store`，零额外通信。
- **进程与运行时快照（Pull 驱动，按需）**：
  - 仅在 `OverviewPanel` 处于**可见且激活**状态时，前端以默认 **2000ms** 间隔（窗口失焦时降频至 5000ms 或暂停）调用 `api.runtimeOverview()`。
  - 面板切走或关闭时立即停止轮询；不新增高频 `Push`，不写入 `pushLog`，不触发存档写盘。
- **前端关联归并**：通过 `sessionKey`（单聊为 `conversationId`，旁聊为 `btw:...`，Space 为 `space:<spaceId>:<sessionId>:<actorId>`）将 `runtimeOverview` 返回的 Adapter 进程及其子进程树精确挂载到对应的会话/Worker 节点下；无法归属到单一会话的共享 Adapter 进程（如多会话复用同一 Agent 进程）归入「共享 Agent 运行时」分组并列出关联的所有会话。

### 4.4 进程树采集、端口发现与安全控制

1. **暴露 Adapter PID**：
   - 扩展 [patches/@cc-heart__acp-hub-core@0.0.1.patch](../../patches/@cc-heart__acp-hub-core@0.0.1.patch)，在 `AcpAgentConnection` 上暴露只读属性 `get pid(): number | undefined`（返回 `this.#process?.pid`），并在 `AcpAgentAdapter` 上透出。
   - 在 [sidecar/src/main.ts](../../sidecar/src/main.ts) 的 `AdapterEntry` 中记录 `startedAt`、`agentId`、`cwd`、`command`，并新增 `runtime_status` RPC，返回 sidecar 自身 PID、每个活跃 `AdapterEntry` 的元信息及关联的 `lives` 会话键列表。
2. **OS 进程树扫描（Go Host）**：
   - 新增平台实现 `internal/host/proc_inspect_unix.go` 与 `internal/host/proc_inspect_windows.go`。
   - **收集范围**：以 `sidecar.cmd.Process.Pid` 以及每个 `termSession.cmd.Process.Pid` 为根，构建父子映射后仅保留这些根 PID 的后代进程（排除无关系统进程）。
   - **采集方式**：
     - macOS / Linux：单次执行 `ps -eo pid=,ppid=,pcpu=,rss=,etime=,comm=,args=` 解析进程树；端口探测按需针对非空闲子进程执行（macOS 用 `lsof -nP -a -iTCP -sTCP:LISTEN -p <pids>`，Linux 优先读 `/proc` 或 `ss`），并设置短超时（如 800ms）确保永不阻塞主流程。
     - Windows：通过 `CreateToolhelp32Snapshot` / PowerShell CIM 轻量查询子进程树（Phase 2 可先聚焦进程列表，端口探测渐进补齐）。
   - **防噪声过滤**：默认折叠无害壳层包装进程（如 `sh -c` 中间层、`npx` 引导进程），突出实际工作进程（如 `node`、`go`、`vitest`、`vite`、`python`），并允许展开查看完整进程树。
3. **进程终止安全边界**：
   - `KillRuntimeProcess(pid int)` 必须执行同步安全检查：现场复核该 `pid` 属于当前 Host 存活的 `sidecar` 子树（但不允许直接杀 `sidecar` 自身）或 `Host.terms` 子树。
   - 校验不通过一律拒绝返回错误，防止远程或异常参数误杀宿主机其他进程。
   - 终止策略：先发送 `SIGTERM`（Unix）/ 优雅关闭，支持可选 `force: true` 时执行进程组 `SIGKILL` / `TerminateProcess`。

### 4.5 单聊子 Agent 可观测性与协议边界

不同 ACP Agent 对“内部子 Agent”的事件上报差异较大，设计上采用**渐进增强，不强绑定单一 Agent**：

1. **统一识别规则（适用于所有 ACP Agent）**：
   - 在 `tool_call` 中识别子 Agent 调用：优先读取规范化元信息（如 `parentToolCallId`、`subagent` 标记），回退到工具名称/标题启发式识别（与 [builder.ts](../../packages/claude-trajectory/src/builder.ts) 保持一致，匹配 `agent` / `task` / `subagent` 等调用）。
   - 若 `tool_call` 处于 `pending` / `in_progress`，在 Overview 的对应会话下渲染为「运行中子 Agent」子节点，展示任务描述（取自 `title` 或 `rawInput.description` / `prompt` 摘要）、已耗时及挂载在其下的子工具数量。
2. **父子关系透传**：
   - 在 `sidecar` 转发 ACP `tool_call` / `tool_call_update` 时，若底层 `update` 或 `_meta` 携带父调用 ID（如 `parentToolCallId` / `parentToolUseId`），保留为标准可选字段 `parentToolCallId`，并在 [transcript.ts](../../web/src/transcript.ts) 的 `ToolCall` 类型中透传（不影响既有存档回放一致性）。
3. **深度回溯联动**：
   - 点击子 Agent 节点，支持一键切到 `trajectory` Tab（或打开详情）查看完整调用链；对于不实时推送子 Agent 内部步骤的 Agent，界面明确提示“运行中（完成后同步完整轨迹）”，避免误导用户。

### 4.6 远程控制（E2EE Remote）兼容

- `RuntimeOverview` 属于只读状态接口，可自然通过既有 E2EE WebSocket RPC 暴露给已授权远程控制端（符合 [RFC 0001](./0001-remote-control.md) 的安全模型）。
- `KillRuntimeProcess` 与 `TermClose` / `Cancel` 具备同等权限级别，沿用既有远程控制端授权校验即可；不在未配对或只读场景开放。

---

## 5. 协议与 API 草案

### 5.1 Sidecar NDJSON RPC（新增）

请求：`{"id": 42, "method": "runtime_status", "params": {}}`

响应：
```json
{
  "pid": 12345,
  "startedAt": 1766718000000,
  "adapters": [
    {
      "key": "claude-code::/repo::conv-1@0",
      "agentId": "claude-code",
      "cwd": "/repo",
      "command": "claude-code-acp",
      "pid": 12401,
      "startedAt": 1766718012000,
      "users": 1,
      "idle": false,
      "sessionKeys": ["conv-1"]
    }
  ]
}
```

### 5.2 Go Host API（新增）

```go
// RuntimeOverview 返回当前 Host 受管进程、终端、后台任务与 Agent 运行时快照。
// 仅在 Overview 面板可见时按需调用，不写入 pushLog。
func (a *API) RuntimeOverview(ctx context.Context) (RuntimeOverview, error)

// KillRuntimeProcess 终止属于当前 Host（sidecar 或内置终端）进程树内的子进程。
func (a *API) KillRuntimeProcess(pid int, force bool) error

// ReclaimIdleAdapter 主动回收某个空闲的 ACP Agent 适配进程（可选，Phase 2）。
func (a *API) ReclaimIdleAdapter(adapterKey string) error
```

核心返回结构（[internal/host/types.go](../../internal/host/types.go)）：

```go
type RuntimeOverview struct {
    CapturedAt     int64                `json:"capturedAt"`
    SidecarPID     int                  `json:"sidecarPid,omitempty"`
    SidecarAlive   bool                 `json:"sidecarAlive"`
    Adapters       []RuntimeAdapter     `json:"adapters"`
    Terminals      []RuntimeTerminal    `json:"terminals"`
    Processes      []RuntimeProcess     `json:"processes"`      // 受管根 PID 下的工作子进程
    ActiveInstalls []string             `json:"activeInstalls,omitempty"`
    ActiveJobs     []RuntimeJobSummary  `json:"activeJobs,omitempty"`
}

type RuntimeAdapter struct {
    Key         string   `json:"key"`
    AgentID     string   `json:"agentId"`
    AgentName   string   `json:"agentName"`
    Cwd         string   `json:"cwd,omitempty"`
    Command     string   `json:"command,omitempty"`
    PID         int      `json:"pid,omitempty"`
    StartedAt   int64    `json:"startedAt,omitempty"`
    Users       int      `json:"users"`
    Idle        bool     `json:"idle"`
    SessionKeys []string `json:"sessionKeys"` // 映射到 conversationId / spaceRunKey / btwKey
}

type RuntimeTerminal struct {
    ID        string `json:"id"`
    Cwd       string `json:"cwd"`
    Shell     string `json:"shell"`
    PID       int    `json:"pid,omitempty"`
    StartedAt int64  `json:"startedAt,omitempty"`
    Closed    bool   `json:"closed"`
}

type RuntimeProcess struct {
    PID        int      `json:"pid"`
    PPID       int      `json:"ppid"`
    OwnerKind  string   `json:"ownerKind"`            // "adapter" | "terminal" | "sidecar"
    OwnerID    string   `json:"ownerId"`              // adapter key 或 terminal id
    SessionKey string   `json:"sessionKey,omitempty"` // 可唯一归属时的会话键
    Name       string   `json:"name"`
    Command    string   `json:"command"`
    CPUPercent float64  `json:"cpuPercent,omitempty"`
    MemoryKB   int64    `json:"memoryKb,omitempty"`
    ElapsedSec int64    `json:"elapsedSec,omitempty"`
    Ports      []int    `json:"ports,omitempty"`      // 探测到的本机 LISTEN 端口
}
```

---

## 6. 现有代码改动边界

- **`patches/@cc-heart__acp-hub-core@0.0.1.patch`**：在 `AcpAgentConnection` 与 `AcpAgentAdapter` 上暴露只读 `pid`。
- **`sidecar/src/main.ts`**：
  - `AdapterEntry` 补充 `agentId`、`cwd`、`command`、`startedAt`；
  - 新增 `runtime_status`（及可选 `reclaim_adapter`）RPC；
  - 转发 `tool_call` / `tool_call_update` 时保留可选 `parentToolCallId`。
- **`internal/host/`**：
  - `terminal.go`：`termSession` 记录 `startedAt` 并暴露 `listTerms()`；
  - `runtime_overview.go` + `proc_inspect_unix.go` / `proc_inspect_windows.go`：实现快照聚合、进程树采集、端口探测与受限 `KillRuntimeProcess`；
  - `api.go` / `types.go`：注册 `RuntimeOverview`、`KillRuntimeProcess`。
- **`web/src/`**：
  - `workspaceTabs.ts`、`WorkspacePanel.vue`、`WorkspaceNewTab.vue`：注册 `overview` 全局单例 Tab；
  - `components/OverviewPanel.vue`：实现四分区展示、Current/Global 切换、按需轮询与动作联动；
  - `components/AppSidebar.vue`（或主顶栏）：增加轻量 Activity Pill；
  - `types.ts`、`transcript.ts`、`api.ts`：补齐 Overview 类型定义与可选 `parentToolCallId`。

---

## 7. 分阶段落地计划

- **Phase 1（聚合视图 MVP）**
  - 新增 `overview` Tab、`OverviewPanel.vue` 与常驻 Activity Pill，支持 Current / Global 切换。
  - 纯聚合既有状态：待审批权限、Space 待确认派发、活跃 Chat/Bot/Btw、Space Workers（含并行实例与排队）、进行中的 `tool_call`（高亮 `Agent`/`Task` 和 `execute` 命令）、内置终端列表（补齐 `Host.listTerms()`）与活跃定时任务。
  - 不涉及跨平台 OS 进程扫描与 `acp-hub-core` 补丁，快速验证信息密度和交互路径。

- **Phase 2（真实进程树与端口可见）**
  - 扩展 `acp-hub-core` patch 暴露 `pid`，`sidecar` 实现 `runtime_status`。
  - Go Host 落地 macOS / Linux / Windows 受管子进程树采集、本机监听端口探测及受限 `KillRuntimeProcess`。
  - 在 Overview 面板展示「工作子进程 / 服务」「监听端口直达」与折叠的「底层运行时进程」。

- **Phase 3（深化单聊子 Agent 观测）**
  - 统一透传 `parentToolCallId` / 子 Agent 元信息，在 Overview 与 [ToolTimeline.vue](../../web/src/components/ToolTimeline.vue) / [TrajectoryPanel.vue](../../web/src/components/TrajectoryPanel.vue) 间实现子 Agent 节点展开与一键跳转。
  - 评估按需增量读取运行中 Agent 的本地 session 日志（针对不实时推送内部子步骤的 Agent），以及未来是否接入 ACP `terminal/*` 客户端托管能力以查看子进程实时输出流。

---

## 8. 待决问题（Open Questions）

1. **与 `NotificationPanel` 的关系**：✅ 已决——保持独立，`notifications` 侧重历史消息流，`overview` 侧重当前实时运行态与进程监控。
2. **Activity Pill 的摆放位置**：✅ 已决——放在主区域右上角工作区面板切换按钮旁，全视图随时可见。
3. **进程树刷新频率与端口探测开销**：macOS 上 `lsof` 在连接数较多时偶有几十到上百毫秒开销，是否将进程列表（2s）与端口探测（如 4s 或按需展开时探测）拆频，或提供手动刷新开关？
4. **共享 Adapter 进程的归属展示**：当多个会话复用同一个 ACP Agent 进程时，OS 层面无法单凭 PPID 将某个子进程精确绑定到其中一个会话。是否接受将其归入对应「共享 Agent 进程」组，并通过匹配 `in_progress` 的 `execute` 命令字符串做启发式关联标注？
