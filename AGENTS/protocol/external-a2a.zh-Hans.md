# 基于 A2A v1.0 的外部 Agent 协作

Persona 与任何其他 Agent 的往来，无论在主人的机器之内还是之外，都经过同一个引擎（`server/internal/a2aengine`）。
每次往来是一个信封：发送方、接收方、一条 A2A v1.0 消息（`server/internal/a2awire`，即 Linux Foundation 的
`lf.a2a.v1` 模型）、承载它的绑定，以及接收方的信任区。发往 paired 或 external 的每个 Part 都先过出站红线：含凭据或
私有路径即拒绝；其余交给绑定发送。每次往来都记入审计表 `a2a_audit`（只记形状，不记内容），保留 30 天。

[English version](external-a2a.md)

## 绑定与信任区

| 绑定 | 送达 | 说明 |
| --- | --- | --- |
| `internal-runtime` | 主人电脑上的 Agent 会话 | 沿用现有 `a2a_send` 投递（节点 WebSocket、Mid-Turn Steer、回显确认），原样作为绑定运行。会话按需投影为标准 Agent Card，唯一接口为 `persona://session/<machine>/<session>` 的 `PERSONA-RUNTIME`，不落库。信任区 `owner`。 |
| `standard-a2a-v1` | 经 HTTPS 的标准 A2A v1.0 Agent | JSON-RPC 2.0 或 HTTP+JSON，每个请求带 `A2A-Version: 1.0`；名片声明支持流式时用 `SendStreamingMessage`（SSE）；`GetTask` 退避轮询（2 秒起翻倍，上限 5 分钟）；`CancelTask`；`INPUT_REQUIRED` 在同一任务与上下文上续答。Phase 1 不开公网 webhook。 |
| `reverse-pull-lease` | 防火墙后的私有 Agent | Agent 用受限凭据主动拉取任务，Persona 不向它推送。 |
| `persona-push-v1` | Persona 原有协议的对端 | `persona.a2a.v1` 推送加回调，保持不变。 |

对端的信任区为 `paired`（主人在别处运行的 Agent）或 `external`（他人的 Agent），两者都属于出站区。

## 登记标准 Agent

1. `POST /api/v1/a2a/discover` `{url, egress_policy?, jws_mode?, pinned_thumbprint?}`：以零凭据（不带
   `Authorization`、Cookie 或 API Key）读取 `https://<host>/.well-known/agent-card.json`，返回校验后的名片：接口、技能、
   安全方案及 Persona 能否满足、签名校验结果、警告，以及 `card_sha256`（RFC 8785 规范化名片的 SHA-256）。
2. `POST /api/v1/a2a/peers` `{id, binding: "standard-a2a-v1", card_url, trust_zone, egress_policy, jws_mode,
   pinned_thumbprint?, approved_sha256}`：再次读取名片，若哈希已不是主人批准的那一个，则以 `a2a_card_changed` 拒绝。
   对端接口取名片中第一个协议版本为 1 的 https `JSONRPC` 或 `HTTP+JSON` 接口。
3. `PUT /api/v1/a2a/peers/{id}/credentials/{scheme_id}` 为已批准名片中的某个安全方案保存凭据（见下）；
   `POST /api/v1/a2a/peers/{id}/test` 重新读取名片并试用凭据。

### 名片安全

- 名片不超过 64 KiB、嵌套不超过 16 层、技能不超过 64 个；文本清除控制字符、双向控制字符与零宽字符。Agent 对自身的
  描述及其产出，交给模型前都包进 `<external-agent-card trust="untrusted" peer="…">`，内容无法提前闭合这个信封。
- 签名策略（`jws_mode`）：`off`、`verify_if_present`（默认：未签名可接受，签名校验失败则拒绝）、`required`。签名是对
  去掉 `signatures` 后名片的 RFC 8785 规范化形式所做的 JWS（ES256、ES384、EdDSA、RS256、PS256）。公钥只信任名片同源
  https 上的 `jku` 密钥集，或在其 RFC 7638 指纹等于固定指纹时信任头部内嵌的 `jwk`；设置了固定指纹时 `jku` 的密钥也须匹配。
- 防 Rug-Pull：名片每 6 小时、每次探测与测试时都会重读。接口、安全方案或要求、签名者发生变化，或签名不再通过，对端即被
  暂停（`review.state: pending_review`，并列出 `review.changed`），直到主人以
  `POST /api/v1/a2a/peers/{id}/approve-card {card_sha256}` 批准其看到的那张名片。其他变化直接采纳。暂停期间不接收任务。

### 出站防护

发往标准 Agent、其名片、密钥集与令牌端点的每个请求都经过 `server/internal/egressguard`：域名只解析一次，连接直达经过
检查的地址（防 DNS 重绑定）；TLS 1.2 及以上；不走代理；绝不 `InsecureSkipVerify`。未指定地址、链路本地、云元数据、
组播与保留地址一律拒绝；其余由对端的 `egress_policy` 决定：`public_only`（默认）、`allow_private`（RFC 1918、ULA、
CGNAT）或 `allow_loopback`。名片最多跟随 3 次同源重定向；RPC 不跟随任何重定向。

### 凭据

| 名片中的方案 | 凭据类型 | `PUT …/credentials/{scheme_id}` 的请求体 |
| --- | --- | --- |
| `httpAuthSecurityScheme` Bearer | `bearer` | `{kind, token}` |
| `httpAuthSecurityScheme` Basic | `basic` | `{kind, username, password}` |
| `apiKeySecurityScheme` header、cookie 或 query | `api_key` | `{kind, key}`（query 会被标为弱） |
| `oauth2SecurityScheme` `clientCredentials` | `oauth2_client_credentials` | `{kind, client_id, client_secret, scopes?, confirm_token_url?}` |

`implicit` 与 `password` 流程一律拒绝（`a2a_scheme_unsupported`）。令牌地址必须是 https 并通过出站防护；若与 Agent 接口
不在同一站点，需要 `confirm_token_url: true`（否则返回 409 `a2a_token_url_unconfirmed`）。令牌在过期前 60 秒续期。
密钥与令牌用管理端密钥加密存放在 `a2a_peer_credentials`（已登记于 `db/sealed.go`，密钥轮换时会重新加密）。任何接口
都不返回密钥本身：对端只列出 `has_credential`、`scheme_id`、`interface_origin`、8 位十六进制 `fingerprint` 与
`expires_at`。凭据绑定 `(对端, 方案, 接口源)`，只发往那个精确的源。

## 反向拉取租约

以 `{id, binding: "reverse-pull-lease", name, trust_zone}` 登记，再签发一个持有 `a2a.lease:<peer_id>` 的受限设备凭据
（从不签发不带对端的宽泛形式）。Agent 用这个凭据调用：

| 路由 | 请求体 | 返回 |
| --- | --- | --- |
| `POST /api/v1/a2a/lease/{peer_id}/pull` | `{max?: 1..10, lease_seconds?: 30..3600}` | `{leases: [{lease_id, lease_expires_at, task, skill_hint?}]}`；`task` 是 A2A Task，其 `history` 为 Persona 发出的消息 |
| `POST /api/v1/a2a/lease/tasks/{task_id}/renew` | `{lease_id, lease_seconds?}` | `{lease_expires_at, cancel_requested}` |
| `POST /api/v1/a2a/lease/tasks/{task_id}/report` | `{lease_id, status: TaskStatus, artifacts?: [Artifact], append?}` | `{task_id, state, cancel_requested}` |

租约到期后任务重新排队，到期 5 次后任务失败。`TASK_STATE_INPUT_REQUIRED` 会等待委托方 Agent 回答，回答随下一次拉取送达。
主人取消后，续租与回报都返回 `cancel_requested: true`；回报 `TASK_STATE_CANCELED` 即确认。每个产物不超过 256 KiB，
每个任务的产物合计不超过 4 MiB。

也可以先有凭据。持有唯一权限为 `a2a.lease:<peer_id>` 凭据的 Agent 用 `POST /api/v1/a2a/lease/{peer_id}/pairing`
`{name?, description?}` 申请登记（`personad hub a2a-pair --token-file <文件>` 会发出这个请求），返回
`{peer_id, state: "pending_approval" | "registered", duplicate?, expires_at?}`。申请只在内存中保留 24 小时，不授予任何权限：
主人用 `POST /api/v1/a2a/pairing-requests/{peer_id}/approve` 批准之前（仅主人可调用；列表见
`GET /api/v1/a2a/pairing-requests`），这个 peer 并不存在。批准时会核对发起申请的凭据仍然有效，然后按上面的表单方式登记一个
`paired` 区的 `reverse-pull-lease` peer。`…/reject` 会丢弃申请，并在 10 分钟内拒绝同一标识再次申请。等待中的申请会原样返回，
每个标识每分钟最多申请 6 次，同时最多 20 条申请等待（`429 a2a_pairing_limited`）。

## persona-push-v1 回调

回调凭据绑定到单个对端：`a2a.callback:<peer_id>` 只能回报该对端的任务；对其他对端任务的回报在透露任何信息前即以 403
拒绝。旧凭据持有的宽泛 `a2a.callback` 仍可用于所有对端，并在 Web 端标注为宽泛待迁移。其他绑定的任务不接受回调。
推送对端的 `card_url` 与其端点不同源时，读取名片不会携带其令牌。

## 四个 A2A 工具

工具仍然只有四个（`a2a_sessions`、`a2a_read`、`a2a_send`、`a2a_create`）；外部 Agent 的信息按需逐层展开：

| 调用 | 展示内容 | 上限 |
| --- | --- | --- |
| `a2a_sessions` | 每个已启用对端一行（`kind`、`session_id`、`title`、`about`、`status`、`skills`），最多 20 个，另附 `more` 行 | 每个对端 180 B |
| `a2a_sessions query=…` | 最匹配的 5 个技能：在已批准名片上做本地确定性词匹配 | 600 B |
| `a2a_read peer:<id>` | 名片摘要与近期任务 | 6 KB |
| `a2a_read peer:<id>#skill:<sid>` | 单个技能全文 | 2 KB |
| `a2a_read xa2a_…` | 一个委托任务 | 3 KB |
| `a2a_read xa2a_…#artifact:<aid>` | 单个产物（截断） | 32 KiB |
| `a2a_send peer:<id>#skill:<sid>` | 委托，并写入 `metadata.skillHint` | |
| `a2a_send xa2a_…` | 回答等待输入的 Agent（标准与拉取租约） | |
| `a2a_send xa2a_… cancel:true` | 撤回任务（标准 Agent 会调用 `CancelTask`） | |

只有委托该任务的会话或助手自己的会话可以回答或撤回它。

对外部 Agent 的 `a2a_send`，回答与对本 hub Agent 的一样：`delivery`（排队中为 `waiting`，对方收下为 `delivered`，
被拒绝、发出前被拦下或此前已撤回为 `failed`；本次撤回成功显示 `delivered`）和 `title`（Agent 的名字），以及
`task_id`、`session_id`、`state`。会话记录读旧的回答（没有 `delivery`）时按 `state` 判断。

## 督办以 A2A 任务呈现

`GET /api/v1/a2a/projections?limit=`（仅主人）把被督办的待办只读投影为 A2A Task，不另存任何数据：`todo:<id>`；状态取自
待办及其审核；督办汇报作为 history；每条带证据的验收标准一个产物，另加一个 `review` 产物。只读投影接口保留给旧客户端。
在“设置 → 外部助手”（/settings?tab=connections）管理连接，使用 &connection=ID 定位。
“任务 → 外部委托”（/todos?view=external）仅显示外部委托。旧链接 /outbox/a2a 和 /outbox?view=a2a
进入此页，task 参数定位到委托详情或对应的内部任务。

## 连接的停用与撤销

保存时会核对配置版本和连接身份。连接已变更或撤销时，旧请求返回 HTTP 409 和
`a2a_connection_changed`。记录最近联系时间与分配任务在同一事务内完成，不改变配置版本。
停用后无法再领取任务或延长处理时间，已领取的任务可以在原期限内完成。

移除连接时，系统会终止未完成的本地委托，清除本地凭据并保留撤销记录。历史委托仍可查看。
手动重新添加请使用新标识。已发出的任务无法保证收回，设备凭据还需在签发方撤销。

旧连接仍按原有权限访问。绑定了特定设备凭据的连接需由签发方提供可信证明。
首次匹配的请求只验证联系，不分配任务。

### 在主对话中配对

主对话按需加载 `persona_settings` 的 `connections.a2a` 管理项。用 `get` 查询字段或连接版本。
`add`、`test`、`set` 和 `remove` 只发起提案，返回操作标识、卡片标识、状态和有效期。
管理端核对主对话、会话实例、本人本轮输入、原生会话记录及对应的顶层工具调用。
无法证明调用来源时，请在设置中手动添加。

本人在十分钟内打开完整卡片核对并确认。客户端向 `POST /api/v1/interactions/{id}/resolve`
提交 `allow` 和所选提案的摘要 `action`，并声明 `X-Persona-Connection-Approval: connection_approval_v1`。
服务端重新认证完整设备，将本次决定绑定到卡片和管理端。仅有请求头无法批准。
已记住的授权、渠道回复和通知快捷操作均无效。重启后尚未确认的提案失效，请先核实状态。

对方主动连接时，`credential_ref: existing-match` 仅匹配有效且只授予 `a2a.lease:<peer_id>`
的设备凭据。多个匹配项由本人选择。安装了多个管理端时，不自动认领归属不明的旧凭据。
没有匹配项或指定 `new` 时，先登记并保持停用。确认设备直接向 `POST /api/v1/auth/tokens`
申请一次限定凭据，两分钟内仅把新凭据的标识 `credential_id` 提交到
`POST /api/v1/a2a/connection-operations/{id}/attach`，沿用同一管理端和能力声明。
凭据只能在独立面板中主动复制。复制、离开页面、切换设备或管理端，或满一分钟后自动清除。
响应丢失时请先在设置中核对，撤销未使用的凭据，避免重复签发。

配对和单独检查会开启两分钟的观察期。首次匹配的领取请求只记录联系，即使已有排队任务也返回空列表。
下一次正常请求才能领取工作。系统只向原主对话回传一次结果。超时仅表示这段时间内未收到请求，
后续联系仍可更新验证状态。没有未完成的委托时才能换钥，旧授权立即停止，客户端再向签发方撤销并核实结果。

直接连接时，先由本人允许匿名读取公开名片，再核对实际接口。登记前重新读取并比对名片摘要。
原有推送方式需要明确的 HTTPS 地址。两种方式都不会发送测试任务。名片核实不代表任务接口已通过认证
或可以完成任务。需要提供方密钥的直接连接请使用手动添加。
