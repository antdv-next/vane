# RFC 0001: 零服务器远程控制（多桌面端 · Web/PWA · E2EE）

- **状态**: Implemented (v1)
- **日期**: 2026-12-05
- **相关模块**: `main.go`, `internal/host/`, `web/src/api.ts`

---

## 1. 背景与问题

`x-chat` 已经将核心能力收口到 `host.API` 与 `Push` 事件，并提供了单机 `x-chat serve` 模式。但在“用手机 / 浏览器远程控制多台桌面端（公司 Mac、家里 PC、开发机）”的场景下，存在四个明显缺口：

1. **桌面与远程互斥**：目前 `desktop()` 与 `serve()` 受数据目录锁限制不能同时运行，打开桌面窗口时无法远程接入。
2. **仅限单机同源**：前端 [api.ts](../../web/src/api.ts) 写死相对路径 `api/call/*`，无法在一个控制端里管理和切换多台桌面端。
3. **跨网穿透缺失**：桌面端大多位于 NAT 内网，缺少无公网 IP 时的便捷接入方案。
4. **安全风险高**：控制 `x-chat` 等价于远程 Shell 与代码全量读写，若经过任何隧道或中继，不能仅依赖传输层 TLS，必须默认端到端加密（E2EE）。

**核心约束**：项目方**不运维中心服务器、不做账号系统、不托管用户数据**；所有会话、代码与密钥均保留在用户自己的设备上。

---

## 2. 目标与非目标

### 目标
- **桌面双活**：桌面端运行期间可随时开关远程接入，本地窗口与远程端共享同一个 `host.Host`，消息与权限审批实时同步。
- **一端控多机**：提供纯静态托管的 Web/PWA 控制端，扫码即可纳管多台桌面端并自由切换。
- **默认 E2EE**：无论底层走局域网、Tailscale、临时隧道还是自建中继，业务数据一律在应用层端到端加密。
- **零服务器接入与通知**：支持多种用户侧零成本通道，以及桌面直发的权限审批通知。

### 非目标
- 不建设官方多租户账号体系或托管中继集群。
- 不在云端同步聊天记录、文件或私钥。
- 不自建 APNs / FCM 推送服务端。

---

## 3. 架构概览

```text
+-----------------------------------+
|  Web / PWA 多主机控制端 (纯静态)   |  <- 托管于 GitHub/Cloudflare Pages
|  主机列表 · 本地密钥 · 响应式 UI   |     无账号，配置存本地 IndexedDB
+-----------------+-----------------+
                  |
                  |  统一协议: E2EE WebSocket (X25519 + AEAD)
                  v
   [ 可插拔零成本网络通道（多路由按优先级回退）]
   1. LAN 直连
   2. Tailscale（自动探测，推荐固定多机方案）
   3. cloudflared Quick Tunnel（一键临时公网穿透）
   4. 自定义反代 / 用户自部署 Relay（x-chat relay 或 CF Workers）
                  |
                  v
+-----------------------------------+
|  桌面端 x-chat (macOS/Win/Linux)  |
|  mygo 窗口 <--> host.Host <--> RemoteBridge
|                    |
|              sidecar (ACP)
+-----------------------------------+
```

---

## 4. 核心设计

### 4.1 桌面端与远程共存
- 保留数据目录单实例锁，但在 `desktop()` 中内置可选的 `RemoteBridge`，默认关闭，可在设置中一键启停（兼顾企业/隐私合规）。
- `host.Options.Push` 改为多路分发，同时广播给本地 `mygo` 窗口与已连接的远程会话。
- 仅本机 GUI 有效的接口（`PickFolder`、`OpenEditorWindow`、`Reveal`、`OpenExternal`）在远程侧优雅降级（如选目录改用已有的 `ListDir`）。

### 4.2 统一加密传输层（E2EE WebSocket）
- 远程不再分散使用 HTTP RPC + SSE + 直链文件下载，而是统一走**单条双向 WebSocket**，承载 4 类加密帧：
  - `rpc_req` / `rpc_res`：直接复用 `serve.go` 现有 `methodTable` 反射调用 `host.API`。
  - `push`：流式增量、权限请求、会话状态变更（多机场景下仅对当前激活设备全量推送，后台设备仅推轻量摘要）。
  - `blob_req` / `blob_chunk`：替代 `/api/workspace/file` 明文直链，客户端解密后转 `Blob URL` 渲染。
- **加密模型**：
  - 每次连接用 **X25519** 协商临时会话密钥（前向保密），载荷使用 **AEAD（AES-256-GCM 或 XChaCha20-Poly1305）** 认证加密。
  - 每条消息绑定严格递增的 `seq` 作为 AAD/Nonce 组成，防止中转节点窥探、篡改或重放旧指令（如重放“批准权限”）。
  - 即便走 `cloudflared` 等第三方免费隧道，隧道边缘也只能看到密文帧。

### 4.3 无账号配对与设备授权
> **安全边界说明**：成功配对并批准远程设备，等价于授予该设备**本机完全控制权限**（包含 Agent 权限审批、内置终端 `TermCreate`/`TermWrite` 执行以及全量工作区文件读写）。**请仅配对你自己信任的个人设备，切勿向他人分享配对码或二维码。**

1. 桌面端与控制端首次使用时各自在本地生成长期身份密钥对（桌面端存本地 `remote.json` `0600`；Web 端以不可导出 `CryptoKey` 存 IndexedDB）。
2. 桌面端展示一次性配对二维码/短码（含 `deviceId`、候选连接地址、桌面公钥指纹、一次性配对码）。配对码在首个设备进入待审批状态时立即失效，避免旁观者复用。
3. 手机/浏览器扫码发起握手后，**桌面端弹窗确认**（突出显示设备别名与短指纹供双端核对），确认后写入本机 `authorized_clients` 白名单。
4. 桌面端设置页支持查看所有已授权控制端并随时一键吊销；所有 `Remote*` 管理接口与 `Settings.Remote` 修改均禁止远程设备调用，且远程 `Bootstrap` / `SaveSettings` 返回值与 `settings` 推送均自动剥离 `RelayToken` 与 Webhook 等敏感配置。
5. `x-chat serve` 模式下仅当「远程控制」开关开启时才暴露 `/api/remote/*`；关闭开关后立即断开所有已连远程会话。`deviceId` 由主机公钥确定性派生（`hex(SHA-256(hostPub)[:16])`），自部署 Relay 在 `/relay/host` 注册时无状态校验 `Ed25519` 挑战签名与 `deviceId` 绑定关系，彻底杜绝抢先登记与事后抢占且无需保存持久化状态。

### 4.4 可插拔网络通道与多路由回退
每台桌面端可登记多个候选地址（按优先级排序）：

| 优先级 | 通道 | 适用场景 | 额外依赖 |
| --- | --- | --- | --- |
| 1 | LAN 直连 | 同 Wi-Fi 下低延迟使用 | 无 |
| 2 | Tailscale | 固定地址管理多台电脑（推荐） | 用户本机/手机安装 Tailscale |
| 3 | `cloudflared` Quick Tunnel | 临时出门、零配置公网接入 | 本机或按需下载 `cloudflared` |
| 4 | 自定义域名 / 自部署 Relay | 用户自有 frp / Caddy / VPS / CF Workers | 用户自备 |

控制端连接时按优先级自动探测与回退（例如离家切 5G 后自动从 LAN 回落到 Tailscale 或隧道）。

配对链接与审批直达链接所用的页面域名按「自定义页面域名 → 自定义通道（Custom / Tailscale）地址 → 托管的 GitHub Pages 控制端」取值；远程控制监听端口自带同一套前端，反代到自己的域名即可托管配对页面。当本次配对只给出了 `ws://` 通道时，链接回落到局域网 `http://` 地址，避免浏览器在 https 页面里拦截明文 WebSocket。

### 4.5 零服务器审批通知（Webhook）
针对“Agent 等待权限批准时手机收提醒”的核心场景，不自建推送服务器，改由桌面端直接调用用户配置的通知 Webhook：
- 原生预设 **Bark（iOS）/ ntfy / Telegram Bot / 飞书 / 钉钉 / 企业微信** 模板。
- 触发时机：等待权限审批、会话出错、长任务完成。
- 隐私保护：默认脱敏（仅提示“某设备有待审批请求”，不发命令原文与路径），附带直达 PWA 对应设备与会话的链接。

---

## 5. 现有代码改动边界

遵守仓库 `AGENTS.md` 边界（不修改 `sidecar/` 与 ACP 协议，不引入仅实时生效的前端特例）：

- **`main.go`**：`desktop()` 挂载多播 `Push` 与可选 `RemoteBridge` 生命周期。
- **`internal/host/`**：
  - 新增远程 WebSocket 服务、X25519 + AEAD 帧加解密、配对与 `authorized_clients` 管理；
  - 新增网络探测（LAN / Tailscale）与可选 `cloudflared` 进程管理；
  - 新增 Webhook 通知派发器。
- **`web/src/`**：
  - 将 `api.ts` 抽象为可切换 `Transport`（`mygo` / `direct-http` / `e2ee-ws`）；
  - 新增多主机管理侧栏/切换器、扫码/短码配对流与移动端响应式精简布局；
  - 适配加密文件/图片读取（`Blob URL`）与 PWA manifest。

---

## 6. 分阶段落地计划

- **Phase 1（闭环 MVP）**：桌面双活 + E2EE WebSocket 协议 + 扫码配对与授权撤销 + 静态多主机 PWA。先跑通 **LAN / Tailscale / 自定义地址**。
- **Phase 2（零配置公网）**：集成 `cloudflared` 一键临时隧道 + 客户端多路由自动回退。
- **Phase 3（移动体验完善）**：桌面端 Webhook 审批通知 + 移动端精简交互优化 + 提供可选的 `x-chat relay` 子命令与 Cloudflare Workers 一键部署模板。

---

## 7. 待决问题（Open Questions）

1. **Tailscale 集成深度**：先只自动探测本机已装的 Tailscale CLI，还是后续考虑内嵌 Go `tsnet`（会增加二进制体积约 15–20 MB）？
2. **移动端形态**：Phase 1 先以 Web/PWA 验证体验，后续是否需要用 Capacitor 打包原生 App 壳子？
3. **E2EE 加密库选型**：前端优先使用浏览器原生 WebCrypto（`X25519` + `AES-256-GCM`，零外部依赖），还是引入 `@noble/curves` + `@noble/ciphers` 以统一兼容旧版 Safari / iOS WebView？
4. **控制端配对后如何恢复**：浏览器清理缓存会导致本地密钥丢失（需重新扫码），是否接受此行为作为安全默认，而不需要跨浏览器同步主机列表？
