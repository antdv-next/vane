# RFC 0003: 外部 Agent 远程调用网关（Agent-to-Machine · MCP / CLI · 桌面凭证与权限透传）

- **状态**: In Progress (v3.3 + 源码护栏；PR 1 已实现，PR 2 / PR 3 叠加推进中)
- **日期**: 2026-12-27
- **相关 Issue**: #76
- **前置 RFC**: RFC 0001（零服务器远程控制）、RFC 0002（运行总览面板）
- **核心定位**: 外部 Agent 通过 **MCP 工具 / CLI** 向本机 Vane「派一张任务单、拿结果」。Vane 对外是受限的执行节点，不暴露人类远程桌面通道。

---

## 1. 设计原则（最小骨架）

Phase 1 只做「**提交 → 等待/查询 → 权限透传审批 → 拿结果 / 取消**」与「**引用上一任务新建会话摘要续跑**」。

- 不做任务内 `Steer`、不做机主在任务会话里手动发话/接管、不做调用方自定义 `ModeID`/`Config`、不做 `chainDepth`。
- **不设任务级超时**（对外部任务会话保留 10 分钟无输出提示、关闭 30 分钟强制中断并避开 `AGENT_TURN_CAP_MS`）：任务持续到自然结束、调用方或机主主动取消、凭证吊销/过期、关闭 `Enabled` 或 Vane 重启。
- **默认权限透传（`passthrough`）**：token 由机主本人在桌面端亲手签发，持有有效 token 即代表机主授予其在这台机器上运行与审批外部任务的权限（外部仅允许 `allow_once` / `reject_once`；机主也可在本机界面先到先得审批）。
- **权限策略与目录白名单统一在桌面设置页配置一份**；单个凭证只管身份与吊销。

---

## 2. 策略与凭证：仅桌面 GUI 管理（不提供 CLI / 远程 / loopback 签发接口）

### 2.1 策略文件（`agent_access.json`）
独立存放于 `<DataDir>/agent_access.json`（0600，原子写，**不进 `Settings`**，`SaveSettings` 无法覆盖）：
- `Enabled`：外部 Agent 接入总开关（默认关）。
- `AllowRoots`：允许的工作目录根列表（默认空；显式拒绝覆盖或落入 Vane 自身 `DataDir` 的路径；界面明示这不是 OS 沙箱）。
- `AllowedAgentIDs`：允许的本地 ACP Agent 列表（默认空）。
- `PermissionMode`：仅允许 `"passthrough"`（默认）或 `"auto"`；其他值拒绝、不静默回退。
- `MaxConcurrentTasks`（默认 10）、`MaxSubmitsPerMinute`（默认 30）。无 `timeoutSeconds`。

### 2.2 凭证文件（`agent_credentials.json`）与风险边界
- 唯一签发入口为桌面端「设置 → Agent 接入」；生成高熵随机 token（`vane_at_...`），明文仅展示一次，磁盘只存 SHA-256 哈希。
- **不提供 `vane token create` 等任何 CLI/TUI 创建命令**，**不开 loopback/HTTP 管理接口**，远程 RPC 与 `/api/call/*` 均无法访问管理方法。
- **运行期不重读磁盘**：`agent_access.json` 与 `agent_credentials.json` 仅在启动时读取，运行中以内存为准，不监听、不重新加载；启动时校验界面写入的签名摘要，若发现文件被外部篡改则自动将 `Enabled` 置为 `false` 并向机主告警。
- **剩余风险明示**：同系统用户下运行的其他进程（含任务内 agent）在 OS 层面仍可能直接读写用户目录文件；上述设计消除了一切管理 API 入口并提高了本地文件篡改门槛，但不能替代 OS 级用户隔离或容器沙箱。
- **Phase 1 `serve` 限制**：纯无桌面 `vane serve`（`Mode != "desktop"`）一律不启用 agent 认证分支，忽略磁盘上的 `Enabled: true`。

---

## 3. 管理通道、握手分支与「本机」边界

### 3.1 `AgentAdmin` 仅绑桌面进程
- 策略与凭证管理放在独立类型 `AgentAdmin` 上，**不挂 `host.API`**，因此不进 `methodTable`（`/api/call/*` 返回 404），也不进 `handleRemoteRPC`。
- `main.go` 仅在 `desktop()` 中通过 `mygo.BindAs("AgentAdmin", host.NewAgentAdmin(h))` 绑定。
- 前端通过独立本机封装调用 `AgentAdmin.*`（**不走 `request()`**），并严格要求 `inApp && !isRemoteActive()`；远程控制他机或 `serve` 网页下隐藏「Agent 接入」设置页。

### 3.2 `clientKind: "agent"` 握手分流与隔离
1. `client_hello` 增加明文字段 `clientKind: "agent"`（仅用于选择分支，不授予权限）。
2. `Mode != "desktop"` 或 `AgentAccess.Enabled == false` 直接拒绝。
3. 未认证 agent 连接使用全局独立并发上限（默认 32，与人类连接池隔离）+ 10s 认证超时 + token 校验失败限流。
4. 独立域分隔：agent 分支使用独立 transcript（绑入 `"agent"` 标记）、独立主机签名角色 `"agent-server"`、独立 HKDF info（`x-chat-remote/v1/agent/*`），防止与人类 E2EE 握手跨协议混用。
5. 客户端先核对 `hostPubKey` 并验证 `serverSig`，通过后在 E2EE 加密通道内发送唯一一次 `agent_auth` 帧携带 token；校验失败立即断开，绝不进入已认证集合。
6. 认证通过后放入独立 `agentSessions`（**绝不进入 `rm.sessions`**）：永不投递 `push`、拒绝一切 `blob_req`、`rpc_req` 仅进 `AgentGateway` 白名单；人类会话无法调用 `AgentGateway`。关闭 `Enabled`、吊销凭证或凭证过期时立即断开连接并取消对应运行中任务。

---

## 4. 任务执行、ACP 权限透传与续跑（PR 2）

- 独立 `AgentGateway` 与持久化 `TaskStore`（`<DataDir>/agent_tasks.json`），重启后非终态任务收敛为 `failed`。
- `Submit` / `Get` / `Wait` / `Cancel` / `List` / `RespondPermission` 强制 `task.CredentialID == caller.CredentialID`；幂等键 `(CredentialID, IdempotencyKey)` singleflight 去重。
- **权限透传与安全护栏**：
  - `effectiveAutoAllow` 对 `Meta.TaskID != ""` 仅读取 `agent_access.json`，与 `Settings.AutoAllow` 广播解耦；
  - `passthrough` 下拒绝 Pi / Oh My Pi；
  - 启动发送 prompt 前检查 `open()` 返回的初始模式（`Modes.CurrentModeID` 与 `ConfigOptions`），若为免审批或未识别为需审批模式则先切回需审批模式，失败则置 `failed`；运行中收到 `mode_update`/`config_update` 切到免审批模式立即取消并置 `failed`；
  - Host 层按 `requestId` 加锁实现先到先得，本机 `Respond` 与外部 `RespondPermission` 共用入口，返回 `{applied, state}`；外部仅放行 `allow_once`/`reject_once` 且详情截断（`detailTruncated: true`）时仅允许 `reject_once`；sidecar 瞬时 RPC 失败释放占位避免永久卡死。
- **任务会话守卫与机主取消**：
  - 统一拦截非网关入口对 `Meta.TaskID` 会话的 `Send`/`Steer`/`Interrupt`/`SetMode`/`SetConfig`/`SwitchAgent` 和非终态 `Delete`；
  - 允许机主本机 `Cancel` 取消单个外部任务（统一走网关 `Cancel` 路径将任务置为 `cancelled`）；
  - `host.connect()` 对任务会话目录失效时直接报错，不静默回退 `scratchDir()`；
  - 外部任务默认跳过人类远程 Webhook（`need_you`/`turn_done`）。
- **无超时与看门狗**：任务会话保留 10 分钟无输出提示、关闭 30 分钟强制中断，并避开 `runAgentTurnLocked` 的 30 分钟 `AGENT_TURN_CAP_MS`。
- **续跑与 worktree**：引用同凭证终态源任务注入 `<task-continuation-context>`（同步加入 `stripDisplayContext` 与 `stripInjectedBlocks`）；worktree 复用读任务记录字段，目录缺失报 `worktree_missing`；双向 worktree 占用检查；`ChangedFiles` 由 `worktreeStatus` 提供。

---

## 5. MCP 与 CLI 调用端（PR 3）

- `internal/agentclient`：E2EE WS 客户端，校验 `hostPubKey` + `"agent-server"` 签名、20s 心跳、断线重连不杀任务；token 仅从 `VANE_TOKEN` 或 `--token-file`（校验 0600 权限）读取，不支持 `--token` 明文参数。
- `vane mcp`：stdio MCP server，提供 `submit_task`、`get_task`、`wait_task`、`cancel_task`、`respond_permission`、`list_tasks`。
- `vane agent`：CLI 客户端（支持 `--json`），仅调用任务网关，**不提供本地签发 token 命令**。
