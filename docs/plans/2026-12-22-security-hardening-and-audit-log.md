# 安全加固与审计日志（参照本地 one-api）

## 1. 背景与目标

参照对象是本地 `../one-api`（`ye4293/one-api`）在 2026-12-18 至 12-21 期间的 12 个安全提交。这组提交是对 **2026-12-20 线上入侵**的处置。根据 `one-api/docs/plans/2026-12-20-security-hardening.md`，入侵过程如下：

1. 攻击者利用 `POST /api/github/login` 直接信任客户端提交的 email，以 root 身份登录；
2. root 改密码后，攻击者的旧会话仍然有效；
3. 攻击者通过渠道 `base_url` 和 SMTP 配置探测内网与云元数据地址（SSRF）；
4. 审计日志把 `200 + success:false` 记成了成功。

本项目与 one-api 同源，但认证架构不同：前端 `linkinfra-web` 通过 next-auth 保存后端下发的**永久 `access_token`**，所有后端调用都由 Next 服务端以 `Bearer` 方式发起，浏览器不持有后端 cookie。因此 one-api 的每项加固都需要先判断在本项目里是否适用，不能直接搬代码。

目标：
1. 把 one-api 中适用于本项目的加固移植过来；
2. 新增审计日志，接口形态与 one-api 保持一致，并修掉它实现上的缺陷；
3. 修复本次核查中发现的本项目特有漏洞。这些漏洞不在 one-api 的加固范围内，但比其中任何一项都更紧急。

标注说明：**✅ 已核对**表示我亲自读代码确认过；**🔍 待复核**表示由只读子代理报告并给出了行号，实施前会逐条复核。

## 2. one-api 加固逐项对照

| one-api 提交 | 内容 | 本项目现状 | 处理 |
|---|---|---|---|
| 21c8927c / fd0f1826 | 停用 `/api/github/login`、`/api/google/login` 直传登录接口 | **已防护**：`verifyOAuthLoginSecret` 校验共享密钥，未配置时拒绝，用常量时间比较（`controller/oauth_login.go:52`）✅。这两个接口是 next-auth 的唯一 OAuth 入口 | **不照搬**，删掉会导致 GitHub/Google 登录全部失效。只补一点：注册开关读库，读不到时按关闭处理 |
| 452f3658 | 账号删除或禁用后，旧令牌和会话失效 | **已具备**：`authHelper` 每次请求读库，并检查 `IsAccountUsable` ✅ | 不需要处理 |
| fd0f1826 | 会话绑定凭据指纹，改密码后旧会话立即失效 | **缺失**：主用户改密码**不需要旧密码，也不会轮换 access_token**（`controller/user.go:760`、`model/user.go:300`）✅。只有子用户有类似机制 | **移植并调整**：本项目的凭据就是 access_token，所以改为"改密码必须提供旧密码，并轮换 access_token"；管理员改他人密码、找回密码时同样轮换 |
| fd0f1826 | 出站地址校验（SSRF），覆盖渠道 base_url、模型拉取、渠道测试、SMTP、飞书、relay 客户端 | **缺失**。另外本项目还有一个 one-api 没有的入口：普通用户提交的图片 URL 会被服务端直接 `http.Get`（`common/image/image.go:302`）🔍 | **移植**。在 one-api 的覆盖范围上再加上用户 URL 出口和可灵 callback_url；可信代理问题一并处理（见 4.2） |
| fd0f1826 | OAuth state 一次性消费 | 不适用，本项目没有服务端 OAuth 跳转流程 | 不需要处理 |
| 3979f46c | 渠道 key 不通过接口返回 | **部分已做**：列表、搜索、详情已经 `Omit("key")`（`model/channel.go:312,468,478`）✅；更新接口的响应、key 详情和健康接口、模型拉取和余额查询的错误信息还没检查 🔍 | **移植剩余部分** |
| 41cb23c9 / 405b83de | 渠道 key 用 AES-256-GCM 加密存储 | 缺失 | **移植，需要你决定**（见第 6 节）：一旦写入密文就**不能回滚到旧版本**，主密钥丢失后数据无法恢复 |
| e14b432d / 795d8feb | 用户行为审计日志 | 缺失 | **移植并修正**，见第 3 节 |
| e9d767c9 / e270c2e3 / f55cb175 / 65d5bb9c | 服务端可吊销会话、管理员强制 TOTP、敏感操作 5 分钟内需重新验证（step-up）、停用永久 access_token | 缺失。本项目整个前端依赖永久 access_token | **建议单独立项**：需要和 `linkinfra-web` 联合改造，本计划只做下面这些低成本部分 |
| e9d767c9（低成本部分） | 弱 `SESSION_SECRET` 启动即退出；Cookie 设置 HttpOnly 和 SameSite；安全响应头 | `SESSION_SECRET` 设为示例值时只打日志、不退出；未设置时每个进程随机生成（`common/init.go:53`、`config.go:29`）✅；CORS 已有白名单 ✅ | **移植** |
| 795d8feb | SQL 日志只输出参数化语句，不打印参数值 | 有 `DebugSQLEnabled` 开关（`model/main.go:95`），开启时会打印 key、密码哈希 | **移植**，改动很小 |

## 3. 审计日志设计

### 3.1 与 one-api 保持一致的部分

- 表名 `user_audit_logs`，字段沿用 one-api：`user_id`、`username`、`actor_role`、`action`、`resource_type`、`resource_id`、`method`、`path`、`status_code`、`success`、`client_ip`、`user_agent`、`request_id`、`detail`、`error_msg`。
- 两层采集：
  - `/api` 上挂一个兜底中间件，记录所有写操作，以及登录、登出、注册、重置密码；
  - 关键 handler 通过 `auditlog` 上下文补充语义（action、resource、detail、success）。
- 接口：`GET /api/audit/events`（管理员）、`GET /api/audit/events/self`（本人）。
- action 命名沿用 one-api：`auth.login`、`channel.update`、`token.create` 等。这样两个项目的审计数据可以用同一套方式查询，前端页面也能参考复用。
- 写入失败不影响主流程。

### 3.2 one-api 实现的缺陷，本项目要修正

| # | one-api 的问题 | 后果 | 本项目的做法 |
|---|---|---|---|
| 1 | `request_id` 取自客户端的 `X-Request-ID` 头，列宽 `varchar(100)`，写入前**没有截断** | PostgreSQL 或 MySQL 严格模式下插入会报错，**攻击者带一个超长请求头就能让自己的操作不留审计** | 所有来自客户端的字段在写入前统一截断；`request_id` 只作关联用 |
| 2 | 把请求体整个记下来，再按黑名单脱敏（删掉 `password`，按字段名掩码） | 黑名单总有漏网之处：one-api 已经为渠道 key（3979f46c）和 MFA 验证码（795d8feb）各补过一次。本项目的请求体里还有 Stripe secret、SMTP 密码、OAuth client secret、渠道 key、PAT 等 | **改用白名单**：请求体只记录提交了哪些字段名（例如 `changed_fields: ["base_url","models"]`），只有白名单里的字段（id、name、status、role、quota 前后值等）才记录值 |
| 3 | 默认用 HTTP 状态码 `< 400` 判断成功，依赖各 handler 自己调用 `SetSuccess(false)` | 本项目绝大多数 handler 失败时返回 `200 + success:false`，会被记成成功。one-api 入侵后才发现这个问题 | 和 new-api 一样，把响应体的前 64KB 缓存下来，解析其中的 `success` 字段 |
| 4 | 没有设置可信代理，`client_ip` 能被伪造 | 审计里的 IP 不可信 | 依赖 4.2 的可信代理配置，和审计同一版本上线 |
| 5 | 管理员能看到 root 的所有操作 | 被盗的管理员账号可以借此观察 root 的行为 | 管理员只能看到 `actor_role <= 管理员` 的记录，root 能看全部 |
| 6 | 写在主库 `DB` 里，没有保留策略 | 主库会持续增长 | 写入 `LOG_DB`，不参与 `DeleteOldLog` 的清理；新增 `AuditLogRetentionDays` 配置，默认 0（永久保留），清理动作本身也记审计 |
| 7 | 关键词搜索对 `detail` 做 `LIKE '%x%'`，没有转义 | 全表扫描，通配符可以被注入 | 去掉关键词搜索，只保留按字段精确过滤；pagesize 上限 100 |

### 3.3 本项目特有的埋点

除了 one-api 已经覆盖的登录、渠道、令牌、用户管理，本项目还要覆盖：

- **access_token**：重新生成（`GET /api/user/token`，这个接口应改为 POST，见 4.3）、PAT 的创建和吊销；
- **子用户**：创建、额度划拨和回收、重置密码、删除；
- **额度变更**：补上操作人。现有记录只写了 "Admin changed user quota"，没写是哪个管理员（`controller/user.go:673`）；
- **支付**：Stripe 回调入账、手动完成充值订单；
- **系统选项**：只记录 key 名，不记录值；
- **安全事件**：OAuth 共享密钥校验失败、回调签名校验失败。

## 4. 本项目特有的漏洞修复

这些问题 one-api 的加固里没有涉及，但都能被普通用户直接利用，或者能升级到 root 权限。

### 4.1 P0

| # | 问题 | 位置 | 状态 |
|---|---|---|---|
| P0-1 | 豆包回调没有鉴权，写状态时不带条件，`running` 会把终态改回 `processing`。交替发送 failed 和 running 回调，可以无限退款 | `router/relay-router.go:168`、`controller/doubao_video.go:237-292` | ✅ |
| P0-2 | 可灵回调没有鉴权，扣费金额直接取自回调里的 `final_unit_deduction` | `router/relay-router.go:247`、`controller/kling_video.go:548-583` | ✅ |
| P0-3 | 用户列表、搜索、详情只在 PAT 调用时清空 access_token。管理员用 session 调用就能拿到 root 的永久 token | `controller/user.go:235,286,329` | ✅ |
| P0-4 | 不登录就能重置任何人的密码（`GET /api/reset_password?email=` 直接改成随机密码并发到邮箱） | `controller/misc.go:151` | ✅ |
| P0-5 | 改密码不需要旧密码，也不会轮换 access_token。和 one-api 入侵的第 2 步相同 | `controller/user.go:760` | ✅ |
| P0-6 | 豆包视频每查询一次就重复结算一次，扣的还是查询人的令牌 | `relay/channel/doubao/video_adaptor.go:155` | 🔍 |
| P0-7 | Stripe 套餐回调在 secret 为空时可以伪造；OptionMap 注册的 key 和读取的 key 名称不一致 | `model/charge_order.go:411`、`model/option.go:101,439` | 🔍 |

修复方案：
- **回调（P0-1、P0-2）**：回调 URL 带 HMAC 签名；状态改用条件更新 `WHERE status='processing'`，只有真正完成状态流转的那次才执行退款或扣费，终态不能回退；可灵改用系统计费规则。
- **P0-3**：返回给前端的用户数据去掉 access_token。修复上线后**轮换所有管理员和 root 的 access_token**。
- **P0-4**：改成发送一次性重置链接。
- **P0-5**：改密码必须提供旧密码，改完后轮换 access_token。
- **P0-6**：结算改为条件更新，保证只结算一次；扣费对象改成 `videoTask.UserId`。
- **P0-7**：secret 为空时返回 503；入账金额以服务端配置为准。

### 4.2 P1

- **可信代理**（✅）：`main.go:229` 没有调用 `SetTrustedProxies`，伪造 `X-Forwarded-For` 就能绕过登录、注册、重置密码的 IP 限流（`middleware/rate-limit.go:20,64`）。新增 `TRUSTED_PROXIES` 和 `TRUSTED_PLATFORM` 配置。
- **任务查询越权（IDOR）**（🔍）：视频和图片任务查询普遍不校验任务归属；豆包 v2 的查询路由完全没有鉴权（`router/relay-router.go:164`，✅）。
- **计费负数**（🔍）：`PostConsumeTokenQuota` 收到负数时会给用户加余额；图片的 `n`、视频的 duration 没有上下界。
- **匿名回调**（🔍）：读取 body 没有大小上限，还会把完整 body 写进日志（豆包这一处已确认 ✅）。
- **邮箱枚举**（🔍）。

### 4.3 P2

- 上游网络错误原样返回给用户（🔍）。
- 令牌列表的 pagesize 没有上限；LIKE 查询没有转义（🔍）。
- 余额缓存续期时不回库读取，可能导致超额消费（🔍）。
- 有副作用的接口用了 GET：`/api/user/token`、`clear_quota`、`update_balance`。
- 前面报告过的"邮箱绑定 CSRF"**降级处理**：浏览器不持有后端 cookie，按目前的架构不成立。保留 SameSite 作为纵深防御即可。

## 5. 实施顺序与影响范围

| 批次 | 内容 | 前端联动 | 数据库 |
|---|---|---|---|
| 1 | P0-1 至 P0-7，一条一个 commit，单独发版 | P0-4 需要新增重置页面；P0-5 改密码表单需要加"旧密码"输入框 | 无 |
| 2 | 可信代理、SSRF 出站校验、IDOR、计费下界、匿名回调 body 上限、弱 SESSION_SECRET、Cookie 属性、安全响应头、SQL 参数化日志 | 无 | 无 |
| 3 | 审计日志 | 新增审计页面（`linkinfra-web`，单独 PR） | 新增 `user_audit_logs`（AutoMigrate，只在 `NODE_TYPE=master` 执行，只增不改） |
| 4 | 渠道 key 的剩余返回路径、加密存储（待你决定） | 渠道编辑页 key 输入框留空表示保留原值 | 列不变，内容变成密文，**不能回滚** |
| 另立项 | 服务端会话、管理员 TOTP、step-up、停用永久 access_token | 大改 next-auth 的会话存储 | 新增 `user_sessions` 表和 MFA 字段 |

行为变化：P0-3 修复后管理后台看不到 token；可信代理的默认值如果配错，限流会误伤或继续失效；SSRF 校验默认拒绝内网 base_url，自建内网上游需要显式放行（沿用 one-api 的 `AllowPrivateUpstream` 开关）。

## 6. 需要你决定的事项

1. **one-api 入侵的连带影响（最紧急）**：攻击者在 one-api 上拿到过 root。在 3979f46c 之前，one-api 的渠道接口会返回完整 key。如果两个部署共用了上游渠道 key、SMTP 账号、OAuth client secret 或管理员密码，应该**当作已经泄露并轮换**。这和本次改代码无关，但优先级最高。
2. **前置代理**：线上用的是 nginx、Cloudflare 还是云厂商的负载均衡？这决定可信代理的默认值。
3. **渠道 key 加密存储**：现在做还是以后做？主密钥放在哪里管理？
4. **服务端会话和 MFA**：是否同意单独立项，并联合改造 `linkinfra-web`？
5. **Stripe**：执行 `SELECT key, length(value) FROM options WHERE key IN ('StripeEndpointSecret','StripeEndpointKey');` 确认 secret 是否真的配置了。
6. **排查是否已被利用**：在 `logs` 表里查同一个豆包或可灵 task_id 是否被多次退款或结算。

## 7. 验证方式

- 每次提交前执行 `go build ./... && go vet ./... && go test ./...`。
- 每个漏洞先写一个能复现的测试（修复前必须失败），再修复。按项目教训做变异检查：在仓库外生成去掉修复的源文件副本，用 `go test -overlay` 套上去，对应的测试应当失败。
- 审计日志的测试：
  - 遍历路由表，断言所有写路由都会留下审计；
  - 构造带渠道 key、选项值、密码的请求，断言 `detail` 里不出现这些值；
  - 带超长 `X-Request-ID` 时审计照常写入（用 PostgreSQL 测试，SQLite 不校验 varchar 长度）；
  - 处理失败、返回 `200 + success:false` 的请求被记为失败；
  - 管理员查不到 root 的记录。
- 联调：在仓库外的临时目录用 `NODE_TYPE=master SQLITE_PATH=<临时库> PORT=<端口>` 启动，确认能建表、能写入、能查询。

## 8. 实施结果（2026-12-22）

决策：线上前置为 AWS ALB；渠道 key 加密存储以后做；服务端会话与 MFA 单独立项。

### 已完成（分支 `security-hardening`，前端 linkinfra-web 同名分支）

| 项 | 结果 |
|---|---|
| P0-1 豆包回调 | 回调只作通知、回查上游；条件写入，终态不变 |
| P0-2 可灵回调 | 回调地址 HMAC 签名，不再按 external_task_id 找任务；终态条件抢占 |
| P0-3 access token 泄露 | 管理员查询无条件清空；表单改用 `access_token_tag`；管理员不能改写 token |
| P0-4 找回密码 | 无状态签名链接 + 确认页设置新密码，同时换 token |
| P0-5 改密码 | 需当前密码，换 token 并返回；会话指纹检查扩展到所有用户（前端已配合） |
| P0-6 视频结算 | 豆包只结算一次、记到任务主人；通用状态更新条件写入，失败只退一次款 |
| P0-7 Stripe | 密钥为空时 503，请求体限 1MB；OptionMap key 名修正 |
| P1-1 可信代理 | 默认信任私有网段，只认 X-Forwarded-For |
| P1-2 SSRF | `common/safehttp`：拨号时检查真实 IP；用户 URL 严格策略，上游默认拦内网 |
| P1-3 越权 | 20 个任务查询 / 再生成入口按用户限定；豆包 v2 查询补鉴权 |
| P1-4 计费负数 | 图片 n、视频时长加上下界；阿里按两处 n 中大的计费 |
| P1-5 匿名回调 | 豆包、可灵、Stripe、Flux、Replicate 限制请求体，不记录原文 |
| 弱 SESSION_SECRET / cookie / 安全头 / SQL 日志 | 已完成 |
| 审计日志 | 已完成（后端）；前端页面另开 PR |

### 未完成，需要决定或另行处理

- **P1-7 邮箱枚举**：找回密码已统一响应；注册验证码接口（`/api/verification`）仍返回“已被使用”，改动影响注册体验，需要产品决定。
- ~~P2-1 错误信息泄露网络细节~~、~~P2-2 pagesize 上限与 LIKE 转义~~、~~P2-3 余额缓存续期不回库~~：第三批已完成（见 CHANGELOG）。
- **P2-4 有副作用的 GET：决定暂不做。** 核实 linkinfra-web 的代理不在任何方向转发 cookie，浏览器不持有后端会话 cookie，GET 型 CSRF 在当前架构下不可利用；会话 cookie 已加 SameSite=Lax。改 POST 需同时改前端令牌、渠道余额、清零额度、邮箱绑定多处，收益不抵成本。若以后在后端域名上直接提供带登录的页面（内置 web/default），需要重新评估。
- **P2-5**：未配置 `FLUX_WEBHOOK_SECRET` / `REPLICATE_WEBHOOK_SIGNING_KEY` 时回调不验签。改为拒绝前需确认线上已配置。
- **可灵透传接口**（`RelayKlingTransparent`、带 `video_id` 的请求）：本地查不到归属时会退回用户自己分到的渠道并把 id 原样发给上游；若多个渠道共用同一上游账号，仍可能读到别人的任务。按设计是透传，修法需要权衡。
- **审计**：保留期配置与清理接口未做（目前永久保留）。
- **注册验证码**存在进程内存，多实例下发码与校验可能落在不同实例（原有问题）。
