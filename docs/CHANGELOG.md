# 更新记录 (CHANGELOG)

所有通过 Claude Code 辅助完成的代码变更必须记录在此文件中。

格式要求：每条记录包含日期、分支、变更类型、涉及文件和简要说明。

---

## 2027-01-02

### v0.1.71 消费日志单价、响应时间和分页性能

- 分支 `main`，类型 release、fix。更新 `VERSION`、`docs/CHANGELOG.md`、`AGENT.md` 和[实现计划](plans/2027-01-02-log-prices-and-timing.md)，前后端统一标记为 `v0.1.71`。无需数据库迁移。
- 发布审查修复了混合模态的单价显示。Gemini 原生和 Chat 使用结算时的文本、音频、图片及缓存分项单价，详情与 CSV 采用同一份记录，保留扣费公式。涉及后端 `relay/controller/{context_pricing,gemini,helper,log_request_test}.go`，前端 `lib/log-details.ts`、`sections/log/tables/{columns,log-details}.tsx` 和 `scripts/test-log-details.cjs`。

### fix / perf 消费日志英文单价、响应时间与分页加载

- 分支 `main`，类型 fix、perf。消费日志按请求当时的费率记录英文单价，实际扣费沿用原结算。详情按基本信息、计费与用量分栏，展示实测时间，旧记录只展示可确认的字段。管理员和个人列表先读当前页，必要时异步取总数，切换筛选取消旧请求。
- 后端涉及 `common/log_price.go`、`controller/{channel-test,log}.go`、`model/{log,log_page_test}.go`、`relay/controller/{audio-duration,audio,billing_tag_details_test,claude,gemini,helper,image,log_request,log_request_test,opeai_response,systemone,systemone_billing,text}.go`、`relay/util/common.go`、`router/log_source_test.go`、`AGENT.md`、`docs/CHANGELOG.md` 和[实现计划](plans/2027-01-02-log-prices-and-timing.md)。
- 前端涉及 `app/lib/api-handler.ts`、`components/ui/table/data-table.tsx`、`lib/{log-details,log-page}.ts`、`sections/log/{duration-billing,usage-summary}.tsx`、`sections/log/tables/{columns,index,log-details}.tsx`、`scripts/test-log-details.cjs`，删除已无引用的 `sections/log/tables/log-table.tsx`。

### v0.1.70 选渠与重试错误详情

- 分支 `main`，类型 release。前后端同步标记为 `v0.1.70`，更新 `VERSION`、`docs/CHANGELOG.md` 和 `AGENT.md`。无需数据库迁移。
- 发布审查修复了 Chat 重试准备失败时多算一次上游调用和记录错误渠道的问题。管理端在日志详情展示网关停止原因，保留上游实际状态。涉及后端 `controller/relay.go`、`router/chat_channel_error_test.go`，前端 `sections/log/tables/columns.tsx`、`sections/log/tables/index.tsx`、`lib/log-retry.ts` 和 `scripts/test-log-retry.cjs`。详见[实现计划](plans/2027-01-02-channel-availability-errors.md)。

### fix(relay) 区分选渠查询失败、渠道耗尽和 Chat 上游错误

- 分支 `main`，类型修复。涉及 `model/cache.go`、`model/channel_select.go`、`model/channel_select_test.go`、`middleware/distributor.go`、`controller/relay.go`、`controller/retry_policy.go`、`controller/chat_error.go`、`controller/channel_test_failure.go`、`router/chat_channel_error_test.go`、`router/cross_provider_error_test.go`、`docs/CHANGELOG.md` 和[实现计划](plans/2027-01-02-channel-availability-errors.md)。
- 首次选渠查询失败返回 500，并按请求记录失败阶段、错误类别和连接池状态。Chat 在自动禁用完成后按请求范围核实存活渠道，确认耗尽才生成无渠道 503，其余情况保留最后一次上游的脱敏错误和各次尝试的真实状态。

### v0.1.69 渠道测试失败详情

- 分支 `main`，类型 release。更新 `VERSION` 与 `docs/CHANGELOG.md`，前后端同步标记为 `v0.1.69`。建议先更新后端镜像，再验证控制台的错误详情。
- 发布审查修复了部分模型名被误识别为已配置模型的问题，并在响应超过预读长度时检查完整测试结果。System One 保留实际的 HTTP 状态。涉及 `controller/channel-test.go`、`controller/channel-test-systemone.go`、`controller/channel_test_failure.go` 和 `router/channel_test_error_test.go`。

### fix(channel) 手动测试显示上游失败详情

- 分支 `main`，类型修复。涉及后端 `controller/channel-test.go`、`controller/channel-test-systemone.go`、`controller/channel_test_failure.go`、`controller/channel_test_failure_test.go`、`router/channel_test_error_test.go`，前端 `lib/channel-test.ts`、`sections/channel/tables/{cell-action,models-modal,test-failure}.tsx` 和 `scripts/test-channel-errors.cjs`。
- 手动测试返回脱敏后的原因、错误码和可用的上游 HTTP 状态，识别 HTTP 200 中的错误对象。渠道列表直接显示可复制的详情，模型弹窗按行保留结果并汇总批量测试，重试时清除旧错误。
- 沿用现有接口和自动启停规则，无需数据库迁移。详见[实现计划](plans/2027-01-02-channel-test-errors.md)。

## 2026-12-24

### v0.1.68 渠道管理页面优化

- 分支 `main`，类型 release。前后端同步标记为 `v0.1.68`。更新 `VERSION` 和 `docs/CHANGELOG.md`，沿用现有渠道接口，无需数据库迁移。
- 控制台按可用宽度切换渠道表格与卡片，统一状态和类型筛选，支持行内测试、启停及路由参数编辑。新建和编辑渠道按基本配置、模型与映射、路由与权重、上游巡检分区。
- 列表只向浏览器传递展示所需的字段。移动端渠道测试改用 `POST /api/channel/test/:id`，修复获取上游模型后搜索丢失勾选的问题。

### fix(channel) 局部编辑时保留多密钥设置

- 分支 `main`，类型修复。涉及 `controller/channel.go`、`router/channel_inline_edit_test.go`。
- 渠道启停、修改优先级和权重时保留未提交的密钥选择与导入模式，仍支持显式设置为轮询和覆盖。空白密钥输入不再替换原密钥，前端编辑其他字段时不重复导入已有密钥。
- 关联计划 `docs/plans/2026-12-24-channel-inline-edit.md`。

### v0.1.67 渠道重试与出站代理

- 分支 `main`，类型 release。更新 `VERSION` 和 `docs/CHANGELOG.md`，前后端同步标记为 `v0.1.67`。前端同时包含个人令牌自定义权限的全选和清空操作。
- 发布时先更新后端，再更新前端。新版渠道编辑页使用 `POST /api/channel/fetch_models/:id` 预览代理下的模型列表。

### fix(relay) 在允许的最低优先级用完剩余重试次数

- 分支 `main`，类型 fix。保留首档补一次和逐档下降的顺序。允许的来源都试过后，在最低档优先选未尝试的渠道，再轮换仍启用的渠道，直到成功、用完重试次数或触发停止条件。
- 每次重试只选择一次 Key。下一次选渠前完成自动禁用，通知异步发送。普通选渠仍严格排除指定 ID，保留令牌路由、互通范围、Responses 历史绑定和已开始输出时的限制。
- 涉及 `model/{cache,channel,channel_select,provider_interop_select_test}.go`、`controller/{relay,retry_policy,provider_retry_test}.go`、`monitor/channel.go`、`router/{cross_provider_error,provider_interop,responses_lifecycle,race_on,race_off}_test.go`、`AGENT.md` 和 [选渠说明](token-provider-routing.md)。移除跨 Provider 测试的竞态跳过逻辑。
- 无需改配置或迁移数据。详见[方案与验收](plans/2026-12-24-provider-retry-floor.md)。

### feat(channel) 逐渠道设置出站代理

- 分支 `main`，类型 feat。渠道支持 HTTP、HTTPS、SOCKS5 和 SOCKS5H 代理及用户名密码认证，留空直连。推理、渠道测试、余额查询、模型拉取与巡检、异步任务查询使用对应渠道的配置。代理和上游均执行地址检查，代理凭据从列表和搜索结果中移除。
- 涉及 `common/outbound/proxy*.go`、`service/http_client.go`、`model/channel.go`、`controller/{channel*,relay,ali_video,doubao_video,flux*,kling_video,replicate,xai_video_poller}.go`，以及 Gemini、TypeSafe 和 Vercel 的模型测试、`middleware/behavior_audit.go`、`router/{api-router,channel_proxy_test}.go`、`relay/util/{init,relay_meta}.go`、`relay/channel/{common,video_helper}.go`，各渠道适配器和 `relay/controller/{audio*,image,video,directvideo*}.go`。配套更新 `linkinfra-web` 渠道表单、模型拉取路由、类型、校验与测试，以及 `.env.example` 和 `AGENT.md`。
- 无需迁移数据库。详见[实现计划](plans/2026-12-24-channel-proxy.md)及[部署说明](LinkInfra-前后端部署与环境变量.md#可选的渠道出站代理)。

## 2026-12-23

### v0.1.66 个人访问令牌支持分权限签发和修改

- 分支 `main`，类型 feat、fix。个人令牌可按账号当前角色选择模板及有效期，支持独立改权、撤销、最近使用信息及审计。站点监控仅返回渠道摘要、消费记录和用量统计，渠道写入逐字段授权，原有令牌不会自动获得管理权限。
- 涉及 `model/{personal_access_token,personal_channel,ability,log}.go`、`middleware/{auth,mfa,personal_access_scopes,behavior_audit,logger}.go`、`controller/{personal_access_token,personal_channel,channel,log,option,redemption,user}.go`、`router/{api-router,scoped_access_token_test}.go`、`AGENT.md` 和两份部署及安全说明。配套前端改动涉及访问令牌页面、鉴权代理、审计文案及测试。
- 发布审核修正渠道测试、复制、启停和批量删除的审计标识，以及列表响应成功状态的判断。旧令牌首次改权会同步切换摘要格式，多密钥操作检测并发变更。补充 `middleware/security_test.go`、`router/scoped_access_token_test.go` 与前端审计文案测试，更新 `VERSION`。
- 先由 Master 迁移四个新增列，再依次升级所有后端与前端。见[设计与验收](plans/2026-12-23-scoped-personal-access-tokens.md)和[部署说明](LinkInfra-前后端部署与环境变量.md)。

### v0.1.65 自主开启 MFA，登录和关键操作按需确认

- 分支 `main`，类型 feat、fix。涉及 `model/mfa_login.go`、账号安全和密码重置模型、认证中间件、用户及令牌控制器、路由、审计和回归测试，配套 `linkinfra-web` 同名标签。
- 取消按角色或页面强制验证。已绑定账号通过密码、GitHub 或 Google 登录时，先验证一次性挑战和动态码或备用码，再签发会话。支持自助关闭、换机及重新生成备用码。
- 创建个人访问令牌时，已绑定账号需本会话 5 分钟内的操作授权。未绑定账号需当前密码或纯第三方登录证明。令牌权限仍限普通只读操作。已绑定账号找回密码仍需动态码。
- 本次 MFA 调整不增加环境变量。先更新一个 Master 迁移 `account_securities.login_digest` 和 `login_expires_at`，其余节点共用原有密钥。详见[部署与验收](LinkInfra-前后端部署与环境变量.md)。

### release v0.1.64 关闭 rains3 存储调用

- 分支 `main`，类型 release。涉及 `VERSION`。
- 发布 `ee5dc346`：存储配置为空时上传/删除快速失败或降级，不再请求已弃用端点。

### fix(storage): 关闭已弃用 rains3 S3 存储调用

- 分支 `main`，类型 fix。
- rains3.com 已 502 弃用：控制面移除两台 linkf 服务器 `.env` 中的 `CF_FILE_*`、删除 SSM 参数 `/linkinfra/cf_file_*` 与 deploy-config 映射，并清空数据库 `options` 表中 `CfFileAccessKey`/`CfFileEndpoint` 等值。
- `controller/fileGo.go`、`relay/channel/video_helper.go`：上传/删除入口在存储配置为空时直接返回错误（删除视为无操作），不再构造 S3 客户端发请求；视频/图片结果自动降级保留 base64。
- 新增 `controller/file_storage_disabled_test.go`。

## 2026-12-23

### release v0.1.62 控制台强制 MFA 与账号安全

- 分支 `main`，类型 release。涉及 `VERSION`、`common/config`、`common/outbound`、`controller`、`middleware`、`model`、`relay`、`router`、`service` 和部署文档。
- 新增验证器绑定、换机、备用码和敏感操作五分钟授权。改密校验当前密码并使旧会话失效，找回密码需同时验证邮件码和动态码。保留用户行为审计并记录 MFA 操作。私有上游改用逐个 IP 放行。
- 升级时同步发布 `linkinfra-web`。多节点沿用同一份 MFA 加密密钥，具体步骤见[部署手册](LinkInfra-前后端部署与环境变量.md)和[加固计划](plans/2026-12-22-security-hardening-mfa.md)。

### feat(auth) 支持通过环境变量分发 MFA 加密密钥

- 分支 `main`，类型 feat。
- 涉及 `model/mfa_key.go`、`model/mfa_key_test.go`、`.env.example` 和 `docs/security-hardening-rollout.md`。
- 多个后端实例可通过 `MFA_ENCRYPTION_KEY` 使用同一密钥。未设置时保留文件模式，显式配置错误时拒绝启动。已有绑定可沿用原密钥迁移。[实现计划](plans/2026-12-23-mfa-encryption-key.md)


### release v0.1.63 存储凭据迁移到环境变量

- 分支 `main`，类型 release。涉及 `VERSION`。
- 发布 `e3a1aa8d`：S3/R2 存储凭据改为 `CF_FILE_*` / `CF_IMAGE_*` 环境变量，测试脚本移除写死密钥。部署前需在后端 `.env` 配置上述变量。

### fix(security): 存储凭据迁移到环境变量

- 分支 `main`，类型 fix。关联计划：[存储凭据迁移到环境变量](plans/2026-12-23-env-secrets.md)。
- `common/config/config.go`、`model/option.go`：移除写死的 S3/R2 AccessKey/SecretKey/Endpoint 与注释掉的旧 Cloudflare 凭据，改为读取 `CF_FILE_*` / `CF_IMAGE_*` 环境变量；环境变量存在时数据库同名 option 不再覆盖。
- `test_cache.py`、`test_mid_conv_system.py`、`scripts/sub-user-e2e/*`：移除写死的 API Key 与 root 密码（root 密码由 harness 传 `INITIAL_ROOT_PASSWORD`）。
- 测试：`model/env_secrets_test.go`、`model/option_env_test.go`、`controller/option_filter_test.go`。
- **注意**：历史提交中的旧 S3 凭据和 API Key 应视为已泄露并轮换。


## 2026-12-22

### release v0.1.61 安全加固与审计日志

- 分支 `main`，类型 release。涉及 `VERSION`。
- 合入 `security-hardening` 分支（25 个提交）：钉住可灵/豆包/Stripe 回调、任务查询与再生成越权、token 泄露、找回密码与改密的修复；可信代理、SSRF 防护、计费边界、分页/LIKE、余额缓存、网络错误脱敏、基础安全加固；新增用户行为审计日志与查询接口。前端 `linkinfra-web` 同步发布改密表单与审计日志页面。
- 上线前确认：`SESSION_SECRET` 已配且不少于 16 位；没有渠道指向内网地址（否则设 `ALLOW_PRIVATE_UPSTREAM=true`）；发布后轮换 root 与所有管理员的 access token。

## 2026-12-22

### fix(security) 第三批：分页、LIKE、余额缓存与错误脱敏

- 分支 `security-hardening`，类型 fix。关联计划：[安全加固与审计日志](plans/2026-12-22-security-hardening-and-audit-log.md)。
- **分页**（`middleware/pagination.go`、`router/api-router.go`）：`/api` 统一规范分页参数，非正数去掉、超限截断（默认 500，日志/视频/图片导出接口 10000），堵住 `pagesize=-1` 取消分页。
- **LIKE 转义**（`model/dialect.go` 及 token / user / channel / redemption / sub_user / topup / log 的搜索）：用户输入的 `%`、`_` 按字面匹配，统一 `ESCAPE '!'`。PostgreSQL 未实机验证（本机无 PG，未擅自安装）。
- **余额缓存**（`model/cache.go`）：结算后从库里刷新缓存，原实现把缓存原样写回续期，缓存余额持续虚高可超额消费。
- **网络错误脱敏**（`common/safehttp/redact.go`、`relay/channel/openai/util.go`）：返回给用户的上游网络错误只保留类别，不再带渠道地址与端口，原文写系统日志。
- 回归测试与 `go test -overlay` 变异检查均通过；`go build ./...`、`go vet ./...`、`go test ./...` 通过。

### feat(audit) 用户行为审计日志

- 分支 `security-hardening`，类型 feat。关联计划：[安全加固与审计日志](plans/2026-12-22-security-hardening-and-audit-log.md)。
- 涉及 `common/auditlog/`、`model/audit_log.go`、`model/main.go`、`middleware/behavior_audit.go`、`middleware/auth.go`、`middleware/request-id.go`、`controller/audit_log.go`、`controller/user.go`、`controller/password_reset.go`、`router/api-router.go`。
- 新表 `user_audit_logs`（LOG_DB，不参与消费日志清理），中间件挂在整个 `/api` 上记录写操作和有副作用的 GET；接口 `GET /api/audit/events`（管理员，看不到 root 的操作）、`GET /api/audit/events/self`。与 one-api 保持表名、接口与 action 命名一致，但不记录请求体（只记字段名与白名单字段值）、按响应 `success` 判断成败、截断所有客户端字段（客户端 `X-Request-ID` 超过 64 字符或含非常规字符时不采用）。

### fix(security) 第二批：SSRF、可信代理、越权与计费边界

- 分支 `security-hardening`，类型 fix。
- **可信代理**（`middleware/trusted_proxy.go`、`main.go`）：默认只信任私有网段（ALB），只认 X-Forwarded-For；新增 `TRUSTED_PROXIES`、`TRUSTED_PLATFORM`。
- **SSRF**（新增 `common/safehttp`，`common/image/image.go`、Pixverse / Sora / 直连视频参考图、可灵用户回调、`relay/util/init.go`、渠道与飞书 webhook 校验）：在拨号时检查解析后的真实 IP；用户 URL 一律不能连内网，上游默认不能连内网（`ALLOW_PRIVATE_UPSTREAM=true` 放行），云元数据始终拦截。
- **任务查询越权**（`relay/controller/video.go`、`directvideo.go`、`directvideo_xai.go`、`kling_video.go`、`image.go`、`controller/flux.go`、`ali_video.go`、`doubao_video.go`、`router/relay-router.go` 等 20 个入口）：只能查和基于自己的任务；豆包 v2 查询补上令牌鉴权。
- **计费边界**（`relay/controller/helper.go`、`image.go`、`directvideo.go`、`relay/channel/openai/sora_video_adaptor.go`）：图片 n 限 1..100，阿里按根级与 parameters.n 中大的计费，视频时长不合理时按默认值。
- **基础加固**（`common/init.go`、`main.go`、`model/main.go`、`middleware/security_headers.go`、`controller/flux.go`、`relay/channel/flux/adaptor.go`）：弱 `SESSION_SECRET` 拒绝启动，会话 cookie 加 HttpOnly / SameSite / Secure，安全响应头，SQL 调试日志参数化，Flux / Replicate 回调限制请求体并不再记录原文。
- 每项修复有回归测试并做了 `go test -overlay` 变异检查；`go build ./...`、`go vet ./...`、`go test ./...` 通过。
- **上线注意**：先确认没有渠道指向内网地址（否则设置 `ALLOW_PRIVATE_UPSTREAM=true`）；确认已设置足够长的 `SESSION_SECRET`。

### fix(security) 第一批：可被普通用户直接利用的漏洞（P0）

- 分支 `security-hardening`，类型 fix。关联计划：[安全加固与审计日志](plans/2026-12-22-security-hardening-and-audit-log.md)。
- **豆包回调**（`controller/doubao_video.go`）：回调没有鉴权，原实现直接用回调体改任务状态；交替发送 failed / running 可以无限退款。改为把回调当通知、用渠道 key 回查上游；状态写回以旧状态为条件，终态不再变化。
- **可灵回调**（`controller/kling_video.go`、`relay/channel/kling/callback_auth.go`、`relay/controller/kling_video.go`、`common/config/config.go`、`common/init.go`）：回调地址带 HMAC 签名（新增 `CALLBACK_SECRET`，未配置时用 `SESSION_SECRET`），不再按回调体里可伪造的 external_task_id 找任务；终态先条件抢占，重复回调只扣一次。上线 6 小时内放行旧版未签名回调，但金额按系统规则计。
- **用户接口泄露 access token**（`controller/user.go`）：管理员用会话或 token 查询用户能读到 root 的永久 token。改为无条件清空，编辑表单改用不可逆的 `access_token_tag` 指纹判断 token 是否被换过；管理员更新接口不再写入 access_token。
- **找回密码**（`model/password_reset.go`、`controller/password_reset.go`、`controller/misc.go`、`router/api-router.go`）：原接口未登录即可把任意邮箱账号的密码改成随机值。改为发送 30 分钟有效、绑定当前密码哈希的无状态签名链接，用户在确认页自己设置新密码，同时换 access token；注册与否响应一致。
- **改密码**（`controller/user.go`、`model/user.go`、`middleware/auth.go`，前端 `sections/setting/update-user-form.tsx`）：需要当前密码，改完换 access token 并通过响应返回；cookie 会话的 token 指纹检查扩展到所有用户。
- **视频结算与退款**（`relay/channel/doubao/video_adaptor.go`、`relay/controller/video.go`、`model/video.go`）：豆包结果每查一次结算一次，改为条件更新只结算一次并记到任务主人；通用状态更新改为条件写入，并发查询失败任务只退一次款。
- **Stripe 回调**（`model/charge_order.go`、`controller/stripeCharge.go`、`controller/topup_stripe.go`、`model/option.go`）：签名密钥为空时伪造事件能通过验签（测试确认修复前返回 200）。改为直接 503，请求体限 1MB。
- 每项修复均有回归测试，并在仓库外生成去掉修复的副本、用 `go test -overlay` 确认测试失败。`go build ./...`、`go vet`、受影响包的 `go test` 通过。
- **上线注意**：需轮换 root 与所有管理员的 access token；建议配置 `CALLBACK_SECRET`（多实例必须一致）；前端需同时发布 linkinfra-web 的 `security-hardening` 分支。

## 2026-12-09

### feat(auth) 支持多个个人访问密钥

- 分支 `main`，类型 feat。
- 涉及 `model/personal_access_token.go`、`model/main.go`、`controller/personal_access_token.go`、`controller/user.go`、`middleware/auth.go`、`router/api-router.go`、`router/personal_access_token_test.go` 及 linkinfra-web 的个人资料、接口代理和中文文案。
- 个人资料支持命名、创建和单独撤销多把控制台访问密钥。旧系统令牌仍可使用，完整的新密钥仅在创建时显示。[实现计划](plans/2026-12-09-personal-access-tokens.md)

## 2026-12-08

### feat(channel) 新增 Vercel AI Gateway 渠道

- 分支 `main`，类型 feat。
- 涉及 `common/constants.go`、`common/model-provider.go`、`controller/` 的渠道目录、模型巡检和计数入口、`relay/channel/vercel/`、Claude 协议适配与回归测试，以及 linkinfra-web 的渠道表单。
- 注册渠道类型 51，提供默认网关和 Claude 模型选项。支持原生 Messages、OpenAI Chat Completions 转换、Token 计数及实时模型拉取。自动转换模型 ID 只在发送上游时生效，模型巡检按转换后的 ID 比较。
- 验证通过 `go build ./...`、`go vet ./...`、`go test ./...` 及前端 TypeScript 类型检查。本地 HTTP 上游覆盖流式、非流式、鉴权、模型转换与扣费，Vercel 公开目录用于核对模型 ID。[接入计划](plans/2026-12-08-vercel-channel.md)

## 2026-12-05

### refactor(billing) 用户额外折扣统一按 Billing Tag 配置

- 分支 `main`，类型 refactor。
- 涉及 `model/channel_billing_tag.go`、`model/cache.go`、`model/channel_provider.go`、`controller/user.go`、`middleware/distributor.go`、`relay/util/`、`relay/controller/`、Flux 异步结算、前端用户表单和账单明细。
- 移除按渠道类型配置用户折扣的入口和计费规则。已有标签折扣沿用原存储，未匹配标签时使用 1.0。[实现计划](plans/2026-12-05-billing-tag-only-discounts.md) · [配置说明](billing-tag.md)

## 2026-12-03

### feat(token) 分组多选弹窗展示渠道折扣

- 分支 `main`，类型 feat。层级来源接口按当前分组的可用渠道返回渠道折扣范围；控制台支持厂商三态选择、搜索批量操作及子来源折扣展示。
- 涉及 `model/channel_provider.go`、`router/token_provider_routing_test.go`、`docs/token-provider-routing.md`，前端来源选择组件、路由辅助函数、类型、译文与测试。[设计与验证](plans/2026-12-03-source-picker.md)

### feat(routing) 令牌按 Provider 大类和子来源选渠

- 分支 `main`，类型 feat。
- 渠道配置、令牌来源列表、选渠、失败重试和消费日志支持公开分类；旧来源字符串和 Responses 内部兼容组继续使用原语义。控制台支持编辑分类和选择大类或子来源。
- 涉及 `model/channel*.go`、`model/token_provider_routing*.go`、`model/log.go`、`model/metrics_v2_capture.go`、`middleware/auth.go`、`middleware/distributor.go`、`controller/{channel,token,model_plaza,relay,retry_log,retry_policy,kling_video}.go`、`relay/controller/directvideo*.go`、`router/*routing_test.go`、`router/provider_interop_test.go`，前端的渠道表单、令牌表单和路由辅助函数。
- [设计和验证](plans/2026-12-03-provider-sources.md) · [配置示例](token-provider-routing.md)

## 2026-12-02

### release: v0.1.50 子用户（团队成员）管理、管理员按差额改余额、Checkout 退款自动扣回
- **分支**: `main`（自 `sub-user` 快进）
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/releases/v0.1.50-sub-user-management.md`、`docs/plans/2026-11-30-sub-user-management.md`
- **说明**: 发布子用户管理、管理员按差额改余额、Checkout 充值的退款自动扣回，以及发布前代码审查修掉的问题。包含 `f75931c` 到 `7f9e43f` 共 24 个提交。主节点升级时自动迁移：`users` 加 2 列和 1 个索引，`group_configs` 加 1 列，新增 `sub_user_transfers`、`top_up_refunds` 两张表，给四个等级写入默认席位。前端 `ye4293/linkinfra-web` 的 `ee38f53` 到 `e2141bf`（10 个提交，标签 `v0.1.50`）在同一天推送到 `main`，先于后端实例的升级：新前端配 `v0.1.49` 后端验证过，现有页面不变，没有团队入口。线上后端是 `v0.1.49`。升级顺序（先非主节点、后主节点、再把前者重启一遍）和 Stripe 事件的订阅见发布文档的“上线注意”。
- **验证**: 见发布文档。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`、`docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`

发布前请审查者把后端的全部改动只读地过了一遍，报了 15 个问题。每一个都先用测试或真实的二进制复现再改，分成下面四条（`3a53edc`、`1b485d4`、`64b1c56`、`5a35daa`）。四次提交合起来的验证写在这里，不在每一条里重复：

- `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race`。四次提交各自的代码树都单独编译并跑过全量测试。
- 变异检查 87 处，对应的测试全部失败（在最终的代码上整份重跑过）；另有 3 处等价的没有列入（原因写在清单里）。过程中有 5 处没有被抓住：2 处是测试缺口（成员的规则有没有套到主用户身上；记下“还没有就绪”之后间隔之内不再探测），补了断言；3 处当时是等价的写法，其中 1 处（页码小于 1 时按 1）在响应带上实际生效的页码之后测得出来了。
- 真实的 PostgreSQL 16.13（与线上的版本相同）：`TestPG*` 10 个测试带 `-race` 连跑 3 遍通过；只能在 PostgreSQL 上做的变异 14 处（原来的 7 处、这次点名列的 4 处、复审之后的 3 处），对应的测试全部失败。
- 联调脚本（真实的二进制）：`scenario_fresh.py` 在 SQLite 和 PostgreSQL 上各 112 项，`scenario_rollout.py` 67 项和 69 项，`scenario_pg_rolling.py` 两种升级顺序 28 项和 27 项，全部通过。
- 前端的界面走查用这个二进制重跑，241 项全部通过（前端的代码没有变）。
- 修完之后请另一位审查者只读地看了这批修复（复审）：没有发现会多入账、多扣、少扣、重复处理、越权读取、死锁或进程崩溃的问题；另报了 7 条低严重度或存疑的，改了 5 条（已并入下面各条），1 条没有改（登录的响应仍然是先读用户、再问表结构，目前没有后果），1 条没法在本机验证（线上的读写分离代理是不是会话一致）。上面的数字都是复审的修改之后重跑的。

审查指出、这次没有改的（都是原有的行为）：主用户（不是成员）的用户名仍然可以带 `@`；注册时找邀请人出错会被当成没有邀请人；充值入账的事务和控制台鉴权里读整行的查询；套餐订单那条链路的部分退款按整单扣回；登录的响应先读用户、再问表结构。说明和建议见计划文档第 4 节。

### test(sub-user): 测试不再删表；本地 PostgreSQL 的查询接口要带令牌
- **分支**: `sub-user`（`5a35daa`）
- **类型**: test
- **涉及文件**: `model/testutil_test.go`、`model/sub_user_transfer_test.go`、`router/sub_user_test.go`、`router/sub_user_quota_test.go`；`scripts/sub-user-e2e/pg-server.mjs`、`harness.py`
- **说明**:
  - 9 处测试先把表建出来、再用 `Migrator().DropTable` 删掉。它们只碰测试自己的内存库，但与 `CLAUDE.md` 的数据库操作禁令字面上冲突。要“这张表还不存在”时改成建库时就不建它，要“这张表读写不了了”时用回调注入报错。其中 5 处随所在的测试文件进了前两条的提交。
  - `pg-server.mjs` 在本机端口上开着一个连着超级用户的“执行任意 SQL”接口，原来不带任何凭证，密码也是写死的；浏览器里的网页可以向本机端口发请求。现在密码和接口路径里的令牌每次启动随机生成，不接受带 `Origin` 的请求，`Host` 必须是本机这个端口，请求体必须声明为 JSON。逐项试过，联调脚本照常能查库。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`（第 4 节）

### fix(user): 三处读取范围、成员改名的规则、席位的写入顺序、差额的边界
- **分支**: `sub-user`（`64b1c56`）
- **类型**: fix / test
- **涉及文件**: `controller/user.go`、`controller/model_metrics.go`、`controller/log.go`、`controller/stripeCharge.go`、`model/log.go`、`model/charge_order.go`、`model/sub_user.go`、`model/user.go`；测试 `router/access_scope_test.go`、`router/sub_user_self_update_test.go`、`model/user_update_test.go`（均新增）、`model/user_quota_adjust_test.go`
- **说明**:
  - **套餐订单列表**（`GET /api/charge/get_order`，原有的问题）：任何登录的账号都能列出全站所有用户的订单。筛选条件的键名对不上，`DB.Where(...)` 的返回值也没有接住，条件一个都没有进查询；每页的条数没有上限。现在条件累积在同一个查询上，每页最多 100 条，响应里的页码和每页条数是实际生效的值。前端、内置的界面和 CRM 里都没有找到这个接口的调用方。
  - **渠道明细**（`GET /api/model-plaza/metrics/detail`，原有的问题）：被禁用、被删除、被降级的前管理员带着旧的 cookie 仍然拿得到只给管理员看的渠道明细。现在只认可选认证中间件按库里当前的状态写进上下文的角色。
  - **自己的消耗合计**（`GET /api/log/self/stat`，原有的问题）：按日志里的用户名统计，用户名被别的账号再用之后，新账号看到旧账号的消耗。成员删除之后名字就空出来了，这变得常见。改成按用户 id。
  - **成员改自己的用户名**：新的用户名要符合创建时的规则（不能带 `@` 和空白）。原来只在创建时检查，成员可以把用户名改成别人的邮箱，对方就不能用邮箱登录了。写入带着“还没有被主用户删除”的条件。只管成员，主用户照旧。
  - **管理员保存用户时的席位**：原来先写席位，后面的保存失败时接口报失败，席位却已经改掉了。现在先校验、其他字段保存成功之后再写。
  - **按差额改余额**：差额是 int64 的最小值时取负会溢出，余额会被扣成一个很大的负数。
  - **`UpdateUnlessRemoved` 没有 id 时拒绝**（复审指出，兜底）：主键是零值时 GORM 不把它放进条件里，那条语句会改到所有没有删除的用户。现在的调用方都带着 id。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`（2.3、2.9）

### fix(topup): 订单锁、退款事件的解码、Payment Link 建出来的会话、买家不在了的套餐退款
- **分支**: `sub-user`（`1b485d4`）
- **类型**: fix / test
- **涉及文件**: `controller/topup.go`、`controller/topup_stripe.go`、`model/charge_order.go`；测试 `controller/topup_lock_test.go`、`model/charge_refund_pg_test.go`（均新增）、`controller/topup_stripe_refund_test.go`、`model/charge_refund_test.go`、`model/topup_refund_test.go`
- **说明**:
  - **订单锁**（原有的，退款让问题更容易遇到）：解锁之后立刻把锁从表里删掉，同一个订单三个以上回调重叠时，要么有回调永远卡住，要么两个回调同时处理同一个订单、进程退出。在仓库外用只含这把锁的程序复现过。现在锁带着引用计数，没有人拿着也没有人在等的时候才删。
  - **退款事件的解码**：只解用得到的五项；解不出来时回 503，原来是回 200，这笔退款就丢了。
  - **Payment Link 建出来的会话**（原有的问题）：套餐订单的 Payment Link 允许付款人自己加 `client_reference_id`，而 Checkout 充值的 webhook 只凭这一项找订单入账，付一次套餐的钱可能让另一笔没有付款的充值订单也入账。能不能这样做取决于 Stripe 的配置，没有在线上核实，按“可能”处理：带着 `payment_link` 的会话不入账、不标过期，退款时也不算这条链路的订单。
  - **套餐订单的退款**（原有的问题）：买家被批量删除之后，退款事件永远处理不了，返现也不会冲正。现在记为损失，订单照常标成已退款，返现照常冲正。同一个回调收到没有我们的订单号和用户 id 的扣款时不去查库（复审指出）：原来在 PostgreSQL 上会因为类型对不上而回 400，Stripe 一直重试这个与这条链路无关的事件。
- **没有验证的**: 真实的 Stripe 事件；`payment_link` 这一项是按安装的 stripe-go v78 源码里的说明写的。
- **关联计划**: `docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`（2.2）

### fix(sub-user): 滚动发布期间的读取：表结构的探测、缓存的 key、点名要读的列
- **分支**: `sub-user`（`3a53edc`）
- **类型**: fix / test
- **涉及文件**: `model/sub_user.go`、`model/user.go`、`model/token.go`、`model/cache.go`、`model/main.go`、`model/group_config.go`、`model/user_level.go`、`controller/group_config.go`；测试 `model/sub_user_schema_test.go`（新增）、`model/sub_user_test.go`、`model/pg_concurrency_test.go`、`model/user_level_test.go`、`router/sub_user_existing_api_test.go`、`router/console_env_test.go` 和几个只改了缓存 key 的测试文件；`scripts/sub-user-e2e/scenario_pg_rolling.py`
- **说明**:
  - **表结构的探测**：原来用 `Migrator().HasColumn` / `HasTable`，查询出错也返回 false，一次连接失败就成了“还没有就绪”，而“没有就绪”的分支都假定库里没有子用户（被禁用的主用户名下的成员照常可用、成员不按主用户的折扣计价、退款不从成员扣回，都没有报错）。现在分三种：有；数据库明确说没有；出错、不知道。不知道并且从来没有得到过明确答案时按已经就绪处理。猜错了的时候，每个 API 请求都要跑的三条读用户的查询拿到“没有这一列”会自己纠正（记成没有就绪、不带 `parent_id` 再查一次），等级配置的读取接口只认确认过的就绪，其余的地方是这次请求报错（复审指出最初“猜错了都会报错”的说法不成立：读整行的不报错，计价和找邀请人对出错的处理没有声音）。探测的间隔从探测返回的时候算起。
  - **一次读取只问一次**：读用户和读等级配置时对表结构问了两次（或者先读后问），两次之间正好就绪时返回的席位是 0，后台的表单带回来保存就把席位写成 0。主节点现在最后才建余额流水表，排在写入默认席位之后。
  - **缓存的 key**：等级分组、是否可用加上 `v2`，渠道折扣换成 `v3`。原来以“旧实例在线期间没有成员”为由没有换，没有算上回滚之后再升级。
  - **点名要读的列**：预扣费读用户的提醒设置、按邀请码找邀请人、充值之后重算等级的两条读取。之前写的“主节点迁移的那一刻 API 转发不受影响”不成立：余额不多的账号要走预扣费，那里读的是整个用户，在上一个版本的实例上加列之后会失败。**升级顺序因此定为先非主节点、后主节点**，步骤见计划文档 2.12。
  - `scenario_pg_rolling.py` 加了一个余额不多的账号，两种升级顺序的差别测得出来：先升级非主节点时 API 转发一个都不失败；先升级主节点时，上一个版本的实例上这个账号的请求失败了 1 次（403），库里没有扣费。
  - 补上 `6c4f7f2` 那一条漏列的文件：`controller/group_config.go`。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`（2.11、2.12）

### fix(sub-user): 管理员对成员的写入不落到已删除的行上；重置密码后成员的 cookie 会话失效
- **分支**: `sub-user`
- **类型**: fix / test / docs
- **涉及文件**: `controller/user.go`、`model/user.go`、`middleware/auth.go`；测试 `router/sub_user_existing_api_test.go`、`router/sub_user_test.go`、`router/console_env_test.go`；`docs/plans/2026-11-30-sub-user-management.md`
- **说明**: 请另一位审查者单独审了上一个提交（`bfe3760`），结论是非并发的情况修对了，另外指出三点，这次补上。
  - **先查后写的窗口**。上一个提交判断“已删除的成员不能再保存”时看的是不加锁读出来的那一行。主用户的删除正好落在读和写之间时，状态和 access token 不会被写回（上次已经处理），但表单带回来的其他字段会：已删除的行上重新出现用户名，主用户不能再用这个名字建成员；请求里带着余额时（旧前端、脚本），余额被写回已删除的行，下一次清算再归主用户一次，凭空多出一笔。管理员的启用、禁用也有同样的窗口，会把已删除的成员放回成员列表。现在这两处写入都把“还没有被删除”放进 UPDATE 自己的条件里，删除先提交时一行也改不到，返回“已经被删除”。
  - **cookie 会话**。主用户重置成员的密码时换掉了 access token，前端的登录随之失效；但直接调后端登录接口拿到的 cookie 会话里只有用户 id，仍然有效，成员可以用它调 `PUT /api/user/self` 把密码再改回去。现在登录时往会话里存 access token 的指纹，成员的会话每次鉴权时与库里的比对，对不上就失效。只对成员这样做；成员自己重新生成 access token 时会话里的指纹跟着换；没有指纹的会话（滚动发布期间在旧版本的实例上登录的）照旧放行。线上的后端域名不提供自带的界面（首页返回的是 JSON），所以这条路径只有直接调接口的人会走到。
  - **测试**。补上了审查指出的缺口：删除落在读和写之间（在测试钩子里调真实的删除接口来构造时序）、管理员启用和禁用的同一个窗口、已删除成员的 `delete` 动作、什么都没改的保存照常成功、重置之前登录的会话失效。
- **验证**: 变异检查 13 处，对应的测试全部失败；另有 1 处等价的没有列入。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。联调脚本在真实的二进制上 SQLite 和 PostgreSQL 16.13 各跑一遍，全部通过；前端的界面走查用这个二进制重跑，全部通过（数字见提交说明）。
- **没有改的**: 管理员给一个正在被删除的成员按差额加余额时，加上去的钱会随清算归到主用户（钱没有多也没有少，只是没有留在成员那里）。主用户（不是成员）的 cookie 会话在自己换 access token 或改密码之后仍然有效，是原有的行为。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`（2.3、2.9）

### fix(sub-user): 管理员的旧表单不能撤销主用户对成员做的禁用、重置密码、删除
- **分支**: `sub-user`
- **类型**: fix / test / docs
- **涉及文件**: `controller/user.go`、`model/sub_user.go`；测试 `router/sub_user_existing_api_test.go`；`scripts/sub-user-e2e/scenario_fresh.py`；`docs/plans/2026-11-30-sub-user-management.md`、`CLAUDE.md`
- **说明**: 发布前复核时发现的问题（前端的独立审查推断出其中一种，核实后发现有三种）。
  - 管理员的用户表单把读到的整个对象带回来保存，其中有状态和 access token；`PUT /api/user/` 按非零字段写库。以前只有管理员会改这两项。有了成员之后，主用户也能改：禁用成员、重置成员的密码（会换掉 access token）、删除成员。管理员在这之前打开的表单带回来的是旧值，照着写就把主用户做的事撤销了。
  - 用真实的二进制复现了三种情况：禁用的成员被改回启用、又能登录；作废的 access token 被写回去、又能用；删除的成员“复活”（状态启用、用户名恢复、旧 token 可用、重新出现在主用户的成员列表里，而它的余额已经归到主用户）。
  - 现在对成员：带回来的状态或 access token 与库里的不一样时整个保存被拒绝，提示“这个成员在页面加载之后被改过，请重新加载”；比较通过之后这两项仍然不参与写入（比较和写入之间主用户的操作可能正好落进来）；已经删除的成员不能再保存，也不能用 `POST /api/user/manage` 启用、禁用、升降级。管理员要改成员的状态，用启用和禁用，和后台界面的做法一样。
  - 主用户（不是成员）的保存行为没有变。
- **验证**: 新增 1 个接口层测试（先在没改的代码上确认它失败），覆盖三种情况、“比较和写入之间主用户的操作正好落进来”（用测试环境的钩子在读和写之间插入写入）、没有人动过时照常保存、主用户的行为不变；调整 1 个原有测试（它原来用保存接口禁用成员，改成用禁用的接口）。变异检查 10 处，对应的测试全部失败。联调脚本 `scenario_fresh.py` 加了这一段（9 项），在真实的二进制上 SQLite 和 PostgreSQL 16.13 各 112 项全部通过。前端的界面走查加了一节（5 项）：管理员保存旧表单时看到这条提示，成员仍然是禁用的，重新加载之后保存成功；整个走查 239 项全部通过。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。
- **没有改的**: 同样的“旧表单盖掉新值”对表单带回来的其他字段也存在（累计充值、累计消费、请求数、等级），对主用户和成员都是，是原有的行为，不涉及访问权限。根治要让前端的表单只提交它编辑的字段，建议作为下一步单独做。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`（2.9）

### fix(sub-user): 鉴权和计价读用户的查询点名要读的列；在真实的 PostgreSQL 上补做并发和滚动升级的验证
- **分支**: `sub-user`
- **类型**: fix / test / docs
- **涉及文件**: `model/sub_user.go`、`model/user.go`；测试 `model/pg_concurrency_test.go`（新增）、`model/sub_user_test.go`、`router/sub_user_inherit_test.go`；`scripts/sub-user-e2e/pg-server.mjs`、`scenario_pg_rolling.py`（均新增）、`harness.py`、`scenario_fresh.py`、`scenario_rollout.py`；`docs/plans/2026-11-30-sub-user-management.md`、`docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`、`CLAUDE.md`
- **说明**: 发布前复核时做的。线上是 PostgreSQL，而这个分支的测试和联调此前全在 SQLite 上。本机没有 PostgreSQL，用 npm 包 `embedded-postgres` 自带的二进制在临时目录里起了一个 16.13（与线上的版本相同），把联调和并发测试在它上面重跑。
  - **发现并修掉的问题**：滚动发布演练在 PostgreSQL 上失败了。后端开着预编译语句；PostgreSQL 上表加了列之后，已经预编译的 `SELECT *` 再执行会报 `cached plan must not change result type`，直到重新预编译。这个分支把每个 API 请求都要跑的三处读用户的查询（是否可用、等级分组、渠道折扣）从点名列改成了读整行（当初是为了不依赖发布期间还不存在的 `parent_id`）。于是主节点迁移的那一刻，另一个还在运行的新版本实例上：鉴权那一条失败时，一个 API 请求返回 500；计价那一条失败时，折扣被按 1.0 算，这个请求按没有折扣的价格扣费，而且没有任何报错。线上的 `v0.1.49` 这三处本来是点名列的，没有这个问题。
  - **修法**：这三处改回点名要读的列，`parent_id` 只在探测到表结构就绪之后才读（`relayUserColumns`）。就绪前后是两条不同的语句，带 `parent_id` 的那一条只会在这一列存在之后才被预编译。
  - 控制台和管理后台里读整行的查询（登录、会话校验、读单个用户、等级配置）是 `v0.1.49` 原有的写法，这次没有动：主节点迁移的那一刻它们各失败一次再恢复，以前每次给 `users` 加列的发布都是这样。
  - **新增的验证手段**：`pg-server.mjs` 起本地的 PostgreSQL；联调工具设了 `E2E_PG_DSN`、`E2E_PG_QUERY` 就改连它；`scenario_pg_rolling.py` 专门测主节点迁移的那一刻另一个实例上哪些请求会失败；`model/pg_concurrency_test.go` 是只在设置了 `TEST_PG_DSN` 时运行的并发测试（没有设置时跳过，`go test ./...` 不需要数据库）。`scenario_fresh.py` 顺带加了管理员按差额改余额的 5 项。
- **验证**（PostgreSQL 16.13）:
  - 并发测试 8 个，带 `-race` 连跑多遍通过：席位、划拨和回收与扣费同时进行、按差额改余额、同一笔订单的退款事件同时到达、同一个邀请人的几笔返现同时冲正、退款的同时在划拨、删除成员的同时在划拨、加列前后转发路径上的查询不失败。
  - 行锁的变异检查（去掉一处行锁，或者把一处查询改回读整行）：7 处对应的测试每次都失败。另有 2 处去掉之后钱不会算错，测试不一定失败（划拨时成员行的锁、退款时充值用户行的锁：对余额的每次写入都带着读到的余额作条件，去掉锁只会让并发的操作报错、之后重试）。提交时写的是“8 处全部失败、1 处存活”：后来重跑时“退款时充值用户行的锁”那一处有一遍没有被抓住，核实后发现它属于后一类，这里改正。
  - `scenario_fresh.py` 103 项、`scenario_rollout.py` 69 项（含回滚到 `v0.1.49` 和再次升级）、`scenario_pg_rolling.py` 两种升级顺序 23 项和 22 项，全部通过。主节点迁移之后，一直在运行的那个实例上 API 转发一个都没有失败，失败过的是 4 种控制台请求，各一次；余额加已用正好等于充进去的数。
  - SQLite 上：两个联调脚本 103 项、67 项通过；点名列的变异检查 11 处，对应的测试全部失败。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。
- **没有验证的部分**: MySQL（本机没有，线上是 PostgreSQL）。线上的 PolarDB 经过读写分离的代理地址，代理对预编译语句和 `SELECT ... FOR UPDATE` 的转发没有验证过（现有的充值入账已经在线上用同样的写法加锁）。多实例之间的 Redis 缓存。高并发下读整行的控制台查询失效之后要多久恢复，只在测试里看过最坏情况（64 个协程同时打同一条语句时，有小概率拖到连接被换掉，线上默认是 60 秒）。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`（2.11 和第 4 节）

---

## 2026-12-01

### fix(topup): 退款时重算入账的额度，旧版本入账的订单不会多扣
- **分支**: `sub-user`
- **类型**: fix / test / docs
- **涉及文件**: `model/topup_refund.go`；测试 `model/topup_refund_test.go`；`docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`、`CLAUDE.md`
- **说明**: 上一个提交（Checkout 退款）提交之后复查时发现的问题，还没有发布。
  - 订单上没有存入账的额度，退款时要按入账时的算法重新算。第一版一律按订单上的 `money` 折算，这只对 2026-08-20（`62a8344`）之后入账的订单成立：那之后 `money` 是扣手续费后的净额，额度也是按它加的。更早的 Stripe 订单是按 `amount` 入账的，`money` 里是 Checkout 的实付总额，用的是展示币种（日元的订单是一千多）。按 `money` 重算会比当初加的多出很多，封顶在余额上，结果是把用户和它名下子用户的余额扣光。
  - 现在分三种：管理员补单的按 `amount`；有收据链接的按 `money`（收据这一列是改成净额入账之后才有的，只有净额入账的路径会写它）；没有收据链接的分不清是哪一种，取两种算法里小的那个。
  - 结果：任何情况下都不会比当初加的多。旧订单的 `money` 比 `amount` 小时（用了优惠码等）会少扣，少扣的部分要人工调整。
  - 计划文档里补记了前端的结果：充值记录里全额退款的订单显示 `Refunded`（`linkinfra-web` 的 `sub-user` 分支，`96eace9`），界面走查加了这一节，224 项全部通过。
- **验证**: 新增 2 个测试：一个用现在还留着的“按订单金额入账”的路径造出旧订单（日元的、用了优惠码的），连同净额入账的几种情况，核对扣回的数和这笔订单之外的余额；一个是重算规则的表格测试。把重算改回第一版的算法时新测试失败。退款的变异检查 124 处，对应的测试全部失败。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过；两个联调脚本用重新编译的二进制跑过，98 项、67 项通过。
- **没有验证的部分**: 线上的旧订单里 `money` 和 `amount` 实际差多少没有看过（要读生产库）；规则是按代码的提交历史推出来的，不管差多少都不会多扣。
- **关联计划**: `docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`

### feat(topup): Checkout 充值被 Stripe 退款后自动扣回额度
- **分支**: `sub-user`
- **类型**: feat / test / docs
- **涉及文件**: `controller/topup_stripe.go`、`model/topup_refund.go`（新增）、`model/aff_commission.go`、`model/aff_query.go`、`model/main.go`；测试 `model/topup_refund_test.go`、`controller/topup_stripe_refund_test.go`（均新增）；`scripts/sub-user-e2e/harness.py`、`scenario_fresh.py`、`scenario_rollout.py`；`docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`、`docs/plans/2026-11-30-sub-user-management.md`、`CLAUDE.md`
- **说明**: 做子用户管理时发现的现有问题，与子用户无关，确认要修（2026-12-01）。前端现在用的充值入口（`POST /api/user/stripe/pay`）在 Stripe 退款之后不会扣回额度，订单也不会变成退款状态，只能人工调整余额。
  - `/api/stripe/webhook` 增加处理 `charge.refunded`。事件里是这笔扣款，带着扣款总额和**累计**已退的金额；用它的 PaymentIntent 向 Stripe 查 Checkout 会话，取出订单号（充值订单上没有存 PaymentIntent 的 id）。不是这条链路的扣款返回 200、不处理；查询失败、订单还没有入账（退款的事件先到）时返回 503，Stripe 之后会重试。
  - 按退款占扣款的比例扣回入账的额度，支持多次部分退款。规则与套餐订单链路相同：从充值用户的余额里扣，不够时扣到 0 为止，不产生负余额；真实支付的订单同时减累计充值；它是主用户而自己的余额不够时，剩下的从名下子用户的余额里扣；仍然不够的记为损失。邀请返现按同样的比例冲正。不重算等级。
  - 新表 `top_up_refunds`（每个订单最多一行）记处理到哪了：累计已退的金额、累计应扣回和实际扣回的额度、返现应冲正和实际冲正的数。每次事件只处理“累计应扣回的数”与表里记的之间的差额，所以 Stripe 重发的事件、几次部分退款、乱序到达的事件都不会重复扣。
  - 全额退款时订单状态改成 `refunded`；部分退款的订单保持 `success`。
  - 返现的统计：部分冲正的返现记录仍然是“已发放”，邀请人看到的返现合计、管理员报表的返现合计和邀请人排行改成减去已经扣回的部分，报表里“已扣回”的合计算上部分冲正的记录。没有部分冲正的记录时这些数与原来相同。
  - 套餐订单链路（`/api/charge/stripe_callback`）的行为没有变：整笔冲正返现的函数里“从邀请人和它的子用户扣回一笔额度”的部分抽出来与按比例冲正共用，原有的测试没有改动并且通过。
- **上线时要做的**: 全部实例升级完成之后，在 Stripe 后台给 `/api/stripe/webhook` 对应的端点加上 `charge.refunded` 事件。不加的话这部分代码不会被触发，行为与现在相同；提前加的话，旧版本的实例收到这个事件会当作不认识的事件返回 200，这个事件就丢了。订阅之前已经发生的退款不会被自动处理。
- **验证**: 新增 21 个测试（模型层 16 个、webhook 层 5 个）。充值都走真实的建单和入账函数；webhook 的事件用 stripe-go 自带的工具签名、走真实的验签；“按 PaymentIntent 查会话”另有一个测试把 stripe-go 的接口地址指向本地的假服务器，核对实际发出的请求和对响应的解析。变异检查 119 处，对应的测试全部失败（第一遍有 3 处测试缺口，补了测试）；另有 5 处预期存活的单独确认过（2 处是行锁，SQLite 上测不出来；3 处是等价的写法）。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。两个联调脚本加了退款进度表和退款 webhook 的检查，在真实的二进制上 98 项、67 项全部通过。
- **没有验证的部分**: 真实的 Stripe 退款事件，和按 `payment_intent` 查会话的真实返回（按 stripe-go v78 的类型写的，联调脚本不向外部服务发请求）：上线并订阅事件之后要用一笔真实的小额充值做一次部分退款、再做一次全额退款来确认。真实的 PostgreSQL / MySQL 上的行锁和多实例同时收到同一个事件的情况。线上的 webhook 端点现在订阅了哪些事件、有没有别的系统在读 `top_ups.status`，没有核实。拒付（`charge.dispute.*`）和退款被撤销的情况不处理。
- **关联计划**: `docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`

### fix(user): 管理员改余额按差额调整，可以改成 0，不覆盖这期间的余额变化
- **分支**: `sub-user`
- **类型**: fix / test / docs
- **涉及文件**: `controller/user.go`、`model/user.go`；测试 `router/admin_quota_delta_test.go`、`model/user_quota_adjust_test.go`（均新增）；`docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`（新增）
- **说明**: 做子用户管理时发现的现有问题，与子用户无关，确认要修（2026-12-01）。
  - 原来的问题：管理员在后台把余额改成 0，`PUT /api/user/` 返回成功、还写一条“改成了 $0”的日志，库里的余额没有变（`Updates(struct)` 跳过零值）。另外余额是按表单打开时的值整个覆盖的，表单打开到保存之间发生的充值、扣费、划拨会被盖掉。
  - `PUT /api/user/` 新增可选字段 `quota_delta`（额度单位的整数）。提交了就按差额改余额：在事务里锁住用户行，写入的是差额；扣减最多扣到 0，余额不大于 0 时不扣（带条件的 UPDATE，任何数据库上都不会扣成负数）。响应的 `data` 里返回调整之后的余额和实际的差额，日志里写明差额和前后的余额。同时提交了 `quota` 时只用差额。
  - 没有提交 `quota_delta` 的调用方（旧前端、脚本）行为不变：非零的 `quota` 整个覆盖，0 不写。只改了一处：0 没有写进去时不再写那条不属实的日志。
  - 没有让 `quota: 0` 直接生效：这个接口分不清收到的 0 是“管理员要清零”还是“表单带回来的旧值”，让它生效会把表单打开之后到账的充值清掉。
  - 前端（`linkinfra-web` 的 `sub-user` 分支）的用户表单改成：余额没有改就不提交，改了就同时提交最终值和差额，两边可以按任意顺序发布。
- **验证**: 新增 8 个测试（接口层 6 个、模型层 2 个），其中“读出余额之后余额又变了”用 GORM 回调在同一个连接上插入写入来复现。变异检查 23 处，对应的测试全部失败（第一遍有 1 处测试缺口：余额为负时加一笔比欠款小的钱，补了；1 处多余的判断去掉了）；另有 1 处等价的没有列入（增加时走进封顶的分支，分支里什么都不做）。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。界面走查（前端仓库 `scripts/team-walkthrough/walk.mjs`）加了这一节，206 项全部通过：改成 0 生效、表单打开之后到账的钱不被盖掉、余额这期间变少时扣到 0 为止。
- **没有验证的部分**: 真实的 PostgreSQL / MySQL 上的行锁。除了后台表单之外还有没有别的调用方在用 `PUT /api/user/` 改余额（例如 CRM）没有核实；它们不提交 `quota_delta`，行为不变。
- **关联计划**: `docs/plans/2026-12-01-admin-quota-delta-and-checkout-refund.md`

### feat(sub-user): 主用户删除子用户
- **分支**: `sub-user`
- **类型**: feat / test / docs
- **涉及文件**: `model/sub_user_transfer.go`、`model/user.go`、`controller/sub_user.go`；测试 `model/sub_user_delete_test.go`（新增）、`model/sub_user_existing_test.go`、`router/sub_user_test.go`；`scripts/sub-user-e2e/scenario_fresh.py`、`docs/plans/2026-11-30-sub-user-management.md`
- **说明**: 删除方式定下来了（计划文档第 6 节第 9 项，2026-12-01 确认）：状态层面删除，不删行。
  - `POST /api/sub-user/manage` 支持 `delete`。在一个事务里：锁主用户行和子用户行；剩下的余额归到主用户并写流水（正的收回，负的记为主用户的欠款）；再改这一行：用户名改成 `deleted_<uuid>`、状态改成已删除、密码清空、邮箱和第三方登录的账号 id 清空、access token 换成一个新的随机值（这一列有唯一索引，不能都清成空的）。只留 id、余额、归属、累计消费这些记账用的字段。
  - 效果：它的登录、控制台和 API key 立即失效；席位空出；原来的用户名和邮箱可以再用；历史日志和流水保留，主用户仍然可以按 id 查。接口返回删除之前的成员、随删除归到主用户的额度（替它补欠款时是负数）和主用户之后的余额。
  - 只能删自己名下、还没有删除的子用户；别的一律返回 `Member not found.`，不改任何数据。成员账号调用返回 403。
  - 管理员从通用接口（`POST /api/user/manage`、`DELETE /api/user/:id`）删除子用户时，现在也同样清掉登录信息和邮箱。删除主用户的行为没有变，仍然只改用户名和状态。
- **验证**: 新增 5 个模型层测试、1 个接口层测试，扩充 5 个原有测试。变异检查 29 处，对应的测试全部失败（第一遍有 1 处测试缺口：管理员删除余额为 0 的子用户时没有断言登录信息被清掉，补了；1 处变异本身编译不过，修正后重跑）。归属有两层保护（锁子用户行时按归属找，最后的 UPDATE 也带归属条件），两层一起去掉会被测试抓住；只去掉最后那一层时测试仍然通过，说明前一层单独拦得住。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。联调脚本 `scenario_fresh.py` 加了这一段，91 项全部通过；滚动发布演练 63 项通过。
- **没有验证的部分**: 真实的 PostgreSQL / MySQL 上的行锁。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### docs(sub-user): 记录前端的实现、界面走查结果和教训
- **分支**: `sub-user`
- **类型**: docs
- **涉及文件**: `docs/plans/2026-11-30-sub-user-management.md`、`CLAUDE.md`、`docs/CHANGELOG.md`
- **说明**: 前端（`linkinfra-web` 仓库的 `sub-user` 分支，四个提交，没有推送）做完了，这里把计划文档里与它有关的部分改成实现后的样子。后端代码没有改动。
  - 2.10 前端：三个独立的页面（成员、成员用量、余额流水），不是初稿里的一个页面加两个页签；成员账号有两个判断来源（会话里的 `parentId` 和运行时读到的个人资料）；团队入口的显示提示记在 cookie 里，解决服务端渲染时菜单先少一项再跳出来的问题；`LogTable` 多了每页条数上限的参数（成员日志接口每页最多 100 条）；后端不支持席位时管理后台不显示也不提交席位。主用户删除成员的按钮没有做，等删除方式的决定。
  - 第 4 节的前端验证结果：`node:test` 20 项；变异检查 85 处全部有测试失败；`tsc`、`next build` 通过，ESLint 的报告在改动前后相同；界面走查 168 项（真实的后端二进制加临时 SQLite 库、模拟上游、前端的生产构建、无头 Chrome，三种身份实际操作并对着后端的数据核对）；新前端配 `v0.1.49` 后端 25 项。
  - 2.4 记下走查时碰到的一个现有问题，没有改：管理员用 `PUT /api/user/` 把余额改成 0 不生效（`Updates(struct)` 跳过零值，接口返回成功）。人工把余额清零时要注意。
  - 第 5 节第 7 项补充：主用户重置成员的密码或禁用成员之后，成员已经打开的控制台不会自动退出，页面还在但数据为空。
  - `CLAUDE.md` 记下这一轮的教训。
- **验证**: 走查用的后端二进制是这个分支当前的代码；用它重跑了两个联调脚本（75 项、63 项），全部通过。
- **没有验证的部分**: 前端只在 Chrome 上走过；没有连过线上的后端和数据库。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### feat(sub-user): 个人资料里返回已用的席位数
- **分支**: `sub-user`
- **类型**: feat / test / docs
- **涉及文件**: `controller/user.go`、`model/sub_user.go`；测试 `model/sub_user_test.go`、`router/sub_user_existing_api_test.go`；`docs/plans/2026-11-30-sub-user-management.md`
- **说明**: `GET /api/user/self` 多了 `sub_user_seats_used`（名下没有删除的子用户数，禁用的也算；子用户自己看到的是 0）。写前端菜单时发现只靠席位数决定显不显示“团队”入口不够：管理员把一个账号或一个等级的席位调成 0 之后，已有的成员仍然要能禁用、收回余额，入口不能跟着消失。前端改为席位数大于 0 或者已有成员时显示。表结构没有就绪时（发布期间）不去查还不存在的列，返回 0。
- **验证**: 新增 1 个测试、扩充 2 个。变异检查 5 处，对应的测试全部失败。`go build ./...`、`go vet ./...` 通过。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### test(sub-user): 用真实的二进制做本地联调和滚动发布演练，修掉演练发现的一处不一致
- **分支**: `sub-user`
- **类型**: test / fix / docs
- **涉及文件**: `scripts/sub-user-e2e/harness.py`、`scripts/sub-user-e2e/scenario_fresh.py`、`scripts/sub-user-e2e/scenario_rollout.py`（均新增）、`model/sub_user.go`、`controller/user.go`、`model/sub_user_test.go`、`router/sub_user_inherit_test.go`、`CLAUDE.md`、`docs/plans/2026-11-30-sub-user-management.md`
- **说明**:
  - 两个联调脚本，起停真实的二进制、发 HTTP 请求、只读地查库。每次运行在新建的临时目录里用全新的 SQLite 库，不连接任何已有的数据库。用法写在 `harness.py` 开头。
  - `scenario_fresh.py`：全新的库上新版本作为主节点，把子用户的完整流程走一遍，75 项检查。
  - `scenario_rollout.py`：`v0.1.49` 建库 → 新版本的非主节点先启动 → 新版本的主节点迁移（非主节点不重启）→ 回滚到 `v0.1.49` → 再次升级，63 项检查。
  - 演练发现的不一致：主节点迁移完成后的头几秒里，非主节点的成员列表已经显示了席位数（它直接读到了新列），但创建成员仍然返回“还不可用”（它每 5 秒才重新探测一次表结构）。现在没有就绪时生效的席位数一律返回 0（`EffectiveSubUserSeats`），登录响应里的席位设置在没有就绪时返回 -1，与其他读用户的接口一致。
- **验证**: 两个脚本全部通过（75 项、63 项），用仓库里的副本又各跑了一遍。演练里非主节点在主节点迁移完成 4.6 秒后自己用上了新的表结构。这两处改动的变异检查 3 处，对应的测试全部失败。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。
- **没有验证的部分**: 演练用的是 SQLite 和同一台机器上的多个进程。真实的 PostgreSQL / MySQL（行锁、加列时预编译语句的行为）、多实例之间的 Redis 缓存没有验证。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### feat(sub-user): 套餐订单退款时，主用户余额不够的部分从子用户扣回
- **分支**: `sub-user`
- **类型**: feat / test
- **涉及文件**: `model/charge_order.go`、`model/aff_commission.go`、`model/sub_user_transfer.go`；测试 `model/charge_refund_test.go`（新增）
- **说明**: 子用户管理的第 7 步。
  - 套餐订单（`/api/charge/create_order`）退款时，原来只从充值用户自己的余额里扣（不够时扣到 0）。有了划拨之后，主用户把充值划给子用户再退款，钱退回去了，额度却留在子用户那里。现在主用户余额不够的部分继续从名下子用户的余额里扣：只动正的余额，按 id 顺序，已删除子用户剩下的余额也算，不会把谁扣成负数，仍然不够才记为损失。
  - 邀请返现的冲正同样处理：邀请人把返现划给了子用户的，从子用户扣回；累计获赠额和返现记录里的“已扣回”都按实际扣回的合计算。
  - 每个被扣的子用户写一条流水（类型 5，备注里是订单号）和一条日志，主用户也有一条；之后刷新余额缓存。
  - 返现冲正的日志原来写在事务里面，现在在事务提交之后写（事务没有提交成功时不应该留下这条日志）。
  - 没有子用户的账号，退款的结果与原来相同。
- **重要：这只覆盖两条 Stripe 充值链路里的一条**。前端现在用的 Checkout 链路（`/api/user/stripe/pay`，webhook 是 `/api/stripe/webhook`）**不处理退款事件**：退款后额度不会自动扣回，订单也不会变成退款状态。这是现有情况，与子用户无关，这次没有动；它需要单独决定（还要在 Stripe 后台订阅退款事件）。在那之前这条链路上的退款仍然要人工调整余额，调整时要同时看主用户和它名下子用户的余额。套餐订单这条链路线上是否还在使用没有核实。
- **验证**: `stripeChargeRefund` 原来没有任何测试。先写了描述现有行为的测试（余额够、余额不够、余额为负、事件重发、订单或用户对不上），在未修改的代码上通过，再改代码。新测试 7 个，原有的 3 个返现冲正测试没有改动并且通过。“扣子用户时余额刚好被别的请求改了”用 GORM 回调在同一个连接上插入写入来复现。变异检查 32 处，对应的测试全部失败（第一遍有 1 处测试缺口：表结构没有就绪而余额又不够时不能去查子用户，补了测试；2 处变异本身编译不过，修正后重跑）。另有 3 处等价的没有列入：归属条件在列出候选、加锁读、扣款三处各检查一次；扣够之后的提前退出只是少做几次查询。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。
- **没有验证的部分**: 真实的 Stripe 退款事件（测试里直接构造事件对象调用处理函数）；PostgreSQL / MySQL 上的行锁。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### feat(sub-user): 现有的登录、资料、管理员改用户和删除接口认识子用户
- **分支**: `sub-user`
- **类型**: feat / test
- **涉及文件**: `controller/user.go`、`controller/group_config.go`、`model/user.go`、`model/sub_user.go`、`model/sub_user_transfer.go`；测试 `router/sub_user_existing_api_test.go`、`model/sub_user_existing_test.go`（均新增）、`model/sub_user_test.go`
- **说明**: 子用户管理的第 6 步。
  - 登录响应（`POST /api/user/login`）多了 `parent_id` 和 `sub_user_seats`，前端据此区分子用户。
  - `GET /api/user/self` 多了 `parent_id`、`sub_user_seats`（管理员单独设置的值，-1 表示按等级）和 `sub_user_seat_limit`（当前生效的席位数）。子用户看到的分组是主用户的。
  - 管理员更新用户（`PUT /api/user/`）：`parent_id` 永远不通过这个接口写，不管提交的是什么；`sub_user_seats` 提交了并且与已保存的不同才校验（-1 到 500）并单独写入，0 和 -1 都能写进去，没提交、是 `null`、或者表单原样带回时不动。席位校验不过时同一次请求里的其他字段也不保存。
  - 子用户：不能被提升为管理员（提升按钮和更新接口里的 `role` 都拒绝）；不能单独改等级分组和渠道折扣（跟随主用户）；不能有席位。余额、显示名、状态、密码照常可以改。
  - 管理员改了一个用户的分组之后，它和名下子用户的分组缓存立即清除，子用户行上的分组跟着改。**对所有用户**：原来管理员改分组要等分组缓存过期（一个 `SYNC_FREQUENCY`）才对计价生效，现在立即生效。
  - 删除：名下还有没有删除的子用户的主用户不能删除（自己注销、管理员的删除按钮、按 id 删除都拒绝），检查和删除在同一个事务里。管理员删除一个子用户时，在同一个事务里、改名之前把它剩下的余额归到主用户，流水里记的是它原来的用户名。
  - 批量删除是把行从库里删掉：子用户，以及名下有过子用户的主用户（包括子用户都已删除的），不能批量删除，要逐个删除。
  - “表结构就绪”的定义扩大到四处都在：`users` 的两列、`group_configs` 的席位列、`sub_user_transfers` 表。没有就绪时子用户的接口返回“还不可用”。
- **做变异检查时发现并修掉的一个发布期问题**: 管理员在主节点加列之前打开了用户或等级的编辑表单（数据来自先启动的新版本实例），加列之后才保存。那时读到的席位是 0（Go 的零值），保存时会被当成一次修改：用户的席位被写成 0，等级的默认席位被清成 0。现在没有就绪时读用户返回的 `sub_user_seats` 是 -1（按等级，也就是加列之后的默认值），等级配置的响应里不带 `sub_user_seats` 这个字段。有测试覆盖这个时序（加列之前读、加列之后存，实例知道和还不知道表结构就绪两种情况）。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。新增和改写的测试 20 个（路由层 10 个、模型层 10 个）。变异检查 47 处，对应的测试全部失败。第一遍 39 处里有 2 处存活：一处是删除“主用户的行已经不存在”的子用户时的保护（当时的写法里它是多余的，改成让它真正起作用，并有测试守住：这样的账号可以删除、余额留在原处）；另一处就是上面那个发布期问题。另有 1 处等价的没有列入（管理员给子用户设置席位，接口层和模型层各拦一次）。
- **没有验证的部分**: 主用户自己删除子用户的入口还没有开放（删除方式还在讨论），这一步覆盖的是管理员从现有的通用接口删除子用户的情况。真实的 PostgreSQL / MySQL 上的行为。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### feat(sub-user): 主用户查看子用户的调用日志和消耗合计
- **分支**: `sub-user`
- **类型**: feat / test
- **涉及文件**: `model/sub_user_log.go`（新增）、`model/log.go`、`controller/sub_user.go`、`router/api-router.go`；测试 `model/sub_user_log_test.go`、`router/sub_user_log_test.go`（均新增）
- **说明**: 子用户管理的第 5 步。
  - 新接口：`GET /api/sub-user/logs`（日志列表）、`GET /api/sub-user/logs/stat`（同样筛选条件下的消耗合计）。筛选项与用户查自己的日志（`/api/log/self`）相同，另外可以用 `user_id` 指定一个子用户；不指定时是全部子用户。包括已删除的子用户，不包括主用户自己的日志。
  - 返回的列、脱敏和来源名与 `/api/log/self` 完全一致：去掉渠道链路和计费标签，补上来源名。主用户看不到后端的渠道信息。
  - 日志库可以是单独的库，不能和 `users` 连表：先在主库取子用户的 id，再到日志库按 `user_id` 查。不改 `logs` 的表结构和索引。
  - 查全部子用户时必须有时间范围兜底：没有给开始时间时只查结束时间（没给就是现在）之前的 24 小时，范围最长 31 天，超过时拒绝。查单个子用户时没有这个限制。
  - 查全部子用户时最多带 900 个子用户：没有删除的在前，其次是最近删除的。900 来自 SQLite 一条语句最多 999 个参数的限制；席位上限是 500，没有删除的子用户总能全部带上。
  - 消耗合计按 `user_id` 统计，只算消费日志。没有复用现有的 `SumUsedQuota`：它按用户名统计，而子用户删除后用户名会变。
- **写的过程中改掉的两处自己的错误**（都是测试发现的）: 子用户个数的上限最初写的是 1000，在 SQLite 上带满时会超过参数上限；截断时最初只按 id 从新到旧排，长期在用的老成员 id 最小，反复创建、删除过很多成员之后反而会被挤出去。另外第一次写排序时用了 GORM 的 `Order` 不认识的表达式类型，它不报错、直接忽略，排序没有生效。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。新测试 7 个（路由层 4 个、模型层 3 个）：日志库是单独的库（里面没有 `users` 表）时照常工作；带满 900 个 id、所有筛选项都用上的查询在 SQLite 上跑得通；长期在用的老成员不会被大量已删除的新成员挤出去；别人的子用户、主用户的 id、不合法的 `user_id` 一律按找不到处理；31 天的边界（恰好 31 天可以，多一秒不行）。变异检查 41 处，对应的测试全部失败；另有 2 处是等价的（没有子用户时提前返回只是少查一次库），没有列入。
- **没有验证的部分**: “全部子用户”的查询在线上规模的日志表上的执行计划。这是多个 `user_id` 加排序，计划文档里列为风险，需要在接近线上规模的库上看 `EXPLAIN` 才能确定；不理想的话改成必须选一个子用户。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### fix(log): 按时间筛选日志时，边界上会多带出一行或漏掉一行
- **分支**: `sub-user`
- **类型**: fix / test
- **涉及文件**: `model/id_range.go`；测试 `model/id_range_test.go`（新增）
- **问题**: 写子用户日志接口的测试时发现的现有问题，和子用户无关。日志、图片、视频按时间筛选时，先用二分查找把时间换成主键 id 的范围（`findMaxIdByTimestampGeneric`：早于某个时间的最大 id）。这个二分查找从 0 开始记结果，并且在范围缩到只剩一个 id 时不再检查它；答案恰好是那一行时返回的是上一次确认的更小的 id，最极端时返回 0，被调用方理解成“没有更早的行”。最简单的复现：表里只有两行，查询时间落在它们中间，应当返回第一行的 id，实际返回 0。
- **影响**: 开始时间一侧多带出一行更早的记录，结束时间一侧漏掉范围内最新的一行。用到它的地方：用户和管理员的日志列表、消耗合计（`/api/log/stat`、`/api/log/self/stat`）、按小时的图表、控制台“最近一分钟”和“今日”的指标、性能统计、图片和视频列表，以及清理历史日志（`DELETE /api/log`，会少删一行）。是否出错取决于边界两侧的行在二分过程中的位置，线上实际出现的频率没有统计。
- **说明**: 结果从“已经确认早于查询时间的那一行”开始记，范围一直查到空为止。探测时加上了上界：id 不连续时原来的写法会反复取到范围之外的同一行，在空洞里打转。
- **验证**: 新测试 4 个。30 组随机数据（id 不连续、同一秒多行），对每一个时间点都与逐行扫描的结果比较；`applyTimestampIdRange` 对一批开始、结束时间的组合与逐行筛选的结果比较；中间有一百万个 id 的空洞时查询次数不超过 40 次。把旧版的文件套回去逐个运行，这 4 个测试全部失败。变异检查 6 处，对应的测试全部失败；另有 1 处是等价的（确认一行之后下界少跳几个已知为空的 id，结果相同）。`go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过。
- **没有验证的部分**: 这个二分查找假设 `created_at` 随 id 不减，并发写入时相邻的几行可能不满足，这一点没有变（原来的代码注释里已经写了）。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### feat(sub-user): 主用户向子用户划拨余额、收回余额，余额流水和欠款清算
- **分支**: `sub-user`
- **类型**: feat / test
- **涉及文件**: `model/sub_user_transfer.go`（新增）、`model/sub_user.go`、`model/main.go`、`controller/sub_user.go`、`router/api-router.go`、`main.go`；测试 `model/sub_user_transfer_test.go`、`router/sub_user_quota_test.go`（均新增）、`model/sub_user_test.go`、`router/sub_user_test.go`、`router/sub_user_inherit_test.go`
- **说明**: 子用户管理的第 4 步。子用户有自己的余额，请求扣的是子用户自己的余额，转发和计费的代码没有改；这一步只在主用户和它名下的子用户之间搬钱。
  - 新表 `sub_user_transfers`（主节点的 AutoMigrate 创建）：每一次搬动一条流水，和余额的变化在同一个事务里。记主用户、子用户、当时的用户名、类型、额度、操作人和时间。
  - 新接口：`POST /api/sub-user/quota`（`allocate` 划拨、`reclaim` 回收，回收可以用 `all: true` 收回全部）、`GET /api/sub-user/transfers`（流水，可按子用户、类型、时间筛选）。创建子用户的接口多了可选的 `quota`，创建和划拨在同一个事务里，余额不够时不创建。
  - 做法：每一次搬动先锁主用户行，再锁子用户行（顺序固定）；出钱的一方用带条件的 UPDATE，钱不够时一行也改不到，整个事务回滚。划拨、回收和清算都不改变“主用户余额 + 名下全部子用户余额”的总和。
  - 欠款清算：现有的计费允许余额变负，主用户把余额收回之后，子用户还没结算的用量会把它扣成负数。子用户的负余额算主用户的欠款：补到 0，从主用户的余额里扣，不够时主用户被扣成负数。已删除的子用户余额不为 0 时（删除之后才到账的结算和退款）同样归到主用户。打开成员列表、创建、划拨、回收之前先清算；主节点另外每 10 分钟清算一遍全部。
  - 划拨、回收和清算之后刷新 Redis 里的余额缓存，对转发时的余额检查立即可见。两边各写一条日志。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。新测试 24 个（模型层 17 个、路由层 7 个），其中：
  - 随机操作序列（12 个种子，每个 80 步的划拨、回收、消费、删除、清算）：每一步之后一家的余额总和只因为消费而减少；最后按流水重算每个子用户的余额，与库里的一致。
  - “余额在读出和写回之间被别的请求改了”的四种情况（划拨、回收、全部收回、清算），用 GORM 回调在同一个连接上插入写入来确定地复现。
  - 子用户的请求按主用户的分组选渠，走真实的令牌鉴权和分发中间件。
  - 变异检查 83 处，对应的测试全部失败。第一遍有 3 处没有结论（2 处变异本身编译不过，1 处是我把预期失败的测试写多了），修正后重跑通过；另有 1 处是等价的（不显式写流水的时间时 GORM 会自动填），从清单里去掉了。
- **没有验证的部分**: 行锁和加锁顺序在 PostgreSQL / MySQL 上的真实表现（本机没有，只确认了生成的 SQL 带 `FOR UPDATE`；测试库是单连接的 SQLite，“余额在读出和写回之间被改”的情况用回调在同一个连接上插入写入来模拟）；`main.go` 里只在主节点启动定时清算这一行没有测试覆盖；批量更新开启时的真实扣费时序。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### feat(sub-user): 主用户创建、查看、修改、启用和禁用子用户；子用户不能充值、用兑换码和参与邀请
- **分支**: `sub-user`
- **类型**: feat / test
- **涉及文件**: `model/sub_user.go`、`controller/sub_user.go`（新增）、`controller/user.go`、`middleware/auth.go`、`router/api-router.go`；测试 `router/sub_user_test.go`、`middleware/main_account_only_test.go`（均新增）、`model/sub_user_test.go`、`router/console_env_test.go`、`router/user_row_write_test.go`
- **说明**: 子用户管理的第 3 步。删除、余额划拨和日志在后面的提交里。
  - 新接口，都在 `/api/sub-user` 下，只有主用户可以调用：`GET /`（列表，带席位和余额合计）、`POST /`（创建）、`GET /:id`（详情）、`PUT /`（改显示名、重置密码）、`POST /manage`（`enable`、`disable`）。
  - 创建：用户名最长 12 个字符、全站唯一、不能带 `@`、空白和控制字符；密码 8 到 20 位；显示名最长 20 个字符，不填时用用户名。新建的子用户余额为 0，没有注册赠额、邀请码和邀请人，行上的分组取主用户当时的分组。不受注册开关限制。
  - 席位：创建时在事务里锁住主用户这一行，再数已有的子用户（启用和禁用的都算，已删除的不算），满了就拒绝。
  - 创建频率：每个主用户 24 小时内最多创建 max(10, 席位数的 2 倍) 个，没有成功的创建不计入。计数在本进程的内存里，多实例时实际上限要乘以实例数。
  - 归属：按 id 操作子用户的查询都带着“属于当前主用户、没有删除”的条件，这个条件和 id 在同一条 SQL 里。别人的子用户、主用户的 id、已删除的子用户一律返回 `Member not found.`，不区分原因。
  - 重置密码时同时换掉这个子用户的 access token，它已登录的控制台会话失效，API key 不受影响。
  - 禁用和启用立即生效（清 `user_enabled` 缓存）。
  - 新中间件 `MainAccountOnly`：子用户调用时返回 403。挂在子用户接口、兑换码、Stripe 充值、充值下单、加密货币充值地址、邀请相关的四个接口和注销自己上。
  - 读自己的资料（`GET /api/user/self`）不再给子用户兜底生成邀请码。
  - 列表和详情返回专门的结构，不含密码和 access token。数据库出错这类内部错误只返回一句笼统的提示，细节记日志。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。新测试 19 个：路由层 11 个（真实的路由和中间件）、模型层 7 个、中间件 1 个。变异检查 86 处，对应的测试全部失败。第一遍有 6 处没有结论：4 处是变异本身编译不过，改写后重跑；1 处是修改接口里多余的一层保护（事务回滚会撤销越权的改动，所以去掉 UPDATE 的归属条件也测不出来），把事务去掉、让归属条件成为唯一的保护后被测试守住；1 处是测试进程被一个与本次无关的现有测试带崩了（见下）。
- **顺带发现的现有问题（没有修）**: 路由包的测试偶尔整个进程崩溃，堆栈在 `relay/helper/stream_scanner.go:226`：流式转发时每收到一段数据起一个协程去写响应，请求已经结束时这个协程还在 `Flush`，空指针。和本次改动无关（这个文件没有动过）。线上是否会遇到没有核实；协程里的空指针没有 recover，遇到的话会让整个进程退出。
- **没有验证的部分**: 席位检查依赖对主用户行的行锁，本机没有 PostgreSQL 和 MySQL，只确认了这两种数据库上生成的 SQL 带 `FOR UPDATE`，没有在真实的并发下跑过；并发测试跑在单连接的 SQLite 上，事务本来就是串行的。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

## 2026-11-30

### feat(sub-user): 表结构、各等级的默认席位，子用户的分组、折扣和可用状态跟随主用户
- **分支**: `sub-user`
- **类型**: feat / test
- **涉及文件**: `model/sub_user.go`（新增）、`model/user.go`、`model/cache.go`、`model/group_config.go`、`model/user_level.go`、`model/main.go`、`middleware/auth.go`、`controller/group_config.go`；测试 `model/sub_user_test.go`、`router/sub_user_inherit_test.go`（均新增）、`router/console_env_test.go`
- **说明**: 子用户管理的第 2 步，这一步之后还不能创建子用户（创建和管理接口在后面的提交里）。
  - 表结构：`users` 新增 `parent_id`（所属主用户，0 表示主用户，带索引）和 `sub_user_seats`（管理员单独设置的席位，默认 -1 表示按等级）；`group_configs` 新增 `sub_user_seats`（这个等级默认的席位数）。都由主节点的 AutoMigrate 创建。
  - 默认席位：Start 2、Build 3、Scale 6、Enterprise 10。全新的库在初始化等级配置时写入；已有的库在主节点启动时按键名写入一次（options 表的 `MigratedSubUserSeatsV1` 标记），只改还是 0 的行，之后以管理员在等级配置页填的为准。生效的席位数见 `EffectiveSubUserSeats`：单独设置优先，否则按等级，上限 500，子用户总是 0。
  - 继承：`GetUserGroup` 和渠道折扣的读取对子用户返回主用户当前的值（读取时取，不复制）。主用户升级时清掉子用户的分组缓存，并把子用户行上的分组也改过来（只用于显示和回滚到旧版本时）。清主用户的分组、折扣缓存时，子用户的一并清除。
  - 可用状态：新增 `IsAccountUsable`，账号自己是启用状态、子用户还要求主用户是启用状态。令牌鉴权（`IsUserEnabled`）、控制台鉴权、可选认证、账号密码登录都用它。主用户的状态变化时，子用户的 `user_enabled` 缓存一并清除。
  - 等级配置接口（`POST`、`PUT /api/group-config/`）：请求里的 `sub_user_seats` 没有提交、为 `null`、或者与已保存的相同时不写这一列；有变化时校验 0 到 500 的整数并和其他字段在同一个事务里保存。
  - 子用户不能当邀请人（`GetUserIdByAffCode`）。
- **发布兼容**: 新版本的实例可能先于主节点启动，这时新列还不存在。注册不写新列；保存等级配置不带新列；计价和鉴权用到的读取读整行，不点名新列；不取密码的读取在列不存在时把新列一并排除；按 `parent_id` 查子用户的步骤先确认两列都已经存在（确认后不再查，不存在时最多每 5 秒查一次）。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。新测试 19 个：模型层 15 个，路由层 4 个（真实的路由和中间件）。其中一个用真实的启动流程在 SQLite 文件上跑迁移，包括“用户和等级配置已经存在、还没有新列”的升级情况。新列不存在的情况用删掉这几列的测试库模拟。变异检查 45 处，对应的测试全部失败；第一遍有两处没有被抓住（已有的库里 Scale 的默认值、启动时写入默认席位的调用），补了测试后重跑通过。
- **没有验证的部分**: 真实的 PostgreSQL / MySQL 上的加列和默认值；线上四个等级的键名是否就是 `Start`、`Build`、`Scale`、`Enterprise`（对不上的等级席位保持 0，启动日志里会列出来）；真实的 Redis。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

### fix(auth): 禁用和删除用户立即生效，几个接口不再把读到的整行用户写回去
- **分支**: `sub-user`（自 `v0.1.49`）
- **类型**: fix / test
- **涉及文件**: `middleware/auth.go`、`model/user.go`、`model/cache.go`、`controller/user.go`、`common/blacklist/main.go`（删除）；测试 `router/console_env_test.go`、`router/console_auth_test.go`、`router/user_row_write_test.go`、`model/user_enabled_cache_test.go`（均新增）、`router/newsletter_test.go`
- **问题**: 做子用户功能之前读代码发现的三处现有问题，都先用测试在没有修改的代码上复现过。
  1. 禁用或删除用户后，他的 API key 还能继续用最长一个 `SYNC_FREQUENCY`（部署文件里是 120 秒）：令牌鉴权读的是 Redis 里缓存的“用户是否可用”，改状态时没有任何地方清它。重新启用同样要等。
  2. 控制台接口的鉴权只拦“禁用”状态和本实例内存里的黑名单。已删除账号的 access token 仍然能读到资料；在一个实例上禁用、在另一个实例上重新启用的用户，回到前一个实例时仍然被拒，直到那个实例重启；cookie 会话里存的是登录时的状态和角色，被降级的管理员用旧会话仍然能调管理员接口。
  3. 重新生成 access token、取邀请码、读自己的资料（兜底生成邀请码）、绑定邮箱、管理员的启用、禁用、升降级、删除，这些接口读出整行用户、改一个字段、再把整行写回去。读和写之间如果有扣费或充值，余额、已用额度和请求数会被写回成读到的旧值。
- **说明**: 控制台鉴权每次按库里当前的状态和角色判断，只放行启用状态，会话里只用用户 id；内存黑名单不再需要，整个包删除。写用户状态的地方（`User.Update`、`User.Delete`、批量删除、新增的 `UpdateUserStatusAndRole`）清掉 `user_enabled` 缓存。上面第 3 点的接口改成只写各自的列（新增 `RegenerateUserAccessToken`、`UpdateUserEmail`、`EnsureUserAffCode`、`UpdateUserStatusAndRole`，`User.Delete` 只写用户名和状态）；两个请求同时给同一个用户生成邀请码时，后到的不再覆盖先写入的。可选认证中间件 `TryUserAuth` 用同一套规则，不是启用状态的账号按没有登录处理。
- **行为变化**: 用 cookie 会话访问控制台接口时每个请求多一次按主键读用户（现在的前端用 access token，本来就读一次，不受影响）。被禁用的会话，cookie 会随响应清掉（原来是在响应写出之后才清，清不掉）。管理员的用户编辑页保存时仍然按表单里的值整个覆盖余额，这次没有改。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过；`model`、`controller`、`middleware`、`router` 另外带 `-race` 跑过。新测试共 14 个（路由层 13 个、模型层 1 个），把旧版源文件套回去逐个单独运行，其中 10 个失败，其余 4 个守的是没有变化的行为（没有登录返回 401、角色门槛、管理员接口原有的限制、重新生成的 access token 立即替换旧的）。变异检查 26 处（在仓库外生成去掉某处行为的副本，用 `go test -overlay` 套上去），对应的测试全部失败。
- **没有验证的部分**: 真实的 Redis（测试用的是内存里的替身）和多实例；清缓存与另一个请求回填缓存之间的窗口没有消除（写在 `InvalidateUserEnabledCache` 的注释里）。
- **关联计划**: `docs/plans/2026-11-30-sub-user-management.md`

## 2026-11-29

### release: v0.1.49 OAuth 登录按 provider 的账号 ID 认人
- **分支**: `main`（自 `fix/oauth-provider-account-id` 快进）
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/releases/v0.1.49-oauth-provider-account-id.md`、`docs/plans/2026-11-29-oauth-provider-account-id.md`
- **说明**: 发布 OAuth 登录的修复（同一个谷歌或 GitHub 账号重新登录时不再每次注册新账号，修复前建的账号在本人下次登录时按已验证的邮箱认回）。包含 `4b2c064` 和 `8d843d0`。没有表结构变更和数据迁移。前端 `ye4293/linkinfra-web` 的 `538e3a1` 已在同一天推送到 `main`。线上后端是 `v0.1.47`，升级到本版本会连同 `v0.1.48` 一起上线。
- **验证**: 见发布文档。
- **关联计划**: `docs/plans/2026-11-29-oauth-provider-account-id.md`

### fix(oauth): OAuth 登录按 provider 的账号 ID 认人，旧账号按已验证的邮箱认回
- **分支**: `fix/oauth-provider-account-id`（自 `v0.1.48`）；前端 `ye4293/linkinfra-web` 的同名分支
- **类型**: fix / test / docs
- **涉及文件**: `controller/oauth_login.go`、`controller/google.go`、`controller/github.go`、`model/user_oauth_legacy.go`（新增）；测试 `controller/oauth_provider_account_id_test.go`、`model/user_oauth_legacy_test.go`（均新增）；`docs/plans/2026-11-29-oauth-provider-account-id.md`、`docs/CHANGELOG.md`、`CLAUDE.md`
- **问题**: 线上用户换设备后用同一个谷歌账号登录，每次都注册出一个新账号（没有邮箱），原账号进不去。前端把 next-auth 的 `user` 对象原样发给后端，其中 `user.id` 是 next-auth 每次登录随机生成的 UUID；后端自 `v0.1.0` 起按它认人。谷歌的账号 ID 在 `account.providerAccountId` 里，从来没有传过。GitHub 登录相同。库里所有 OAuth 账号的 `google_id` / `github_id` 存的都是随机值，真实的 ID 库里没有。
- **说明**: 请求体新增 `provider_account_id`（provider 的账号 ID）和 `email_verified`，后端认人只用前者；`id` 字段保持原值，旧后端收到新请求时行为不变。UUID 形状的 ID 一律拒绝（400），不再用它建号。按账号 ID 查不到时，如果同一 provider、同一邮箱下恰好有一个存着随机值的旧账号，并且 provider 确认邮箱已验证，就把这一列换成真实的账号 ID 并登录（记一条系统日志）；邮箱未验证或候选多于一个时拒绝登录，不另建新号。认领在检查注册开关之前，封禁和已删除的账号仍然登录不了。没有表结构变更。
- **前端改动**（`ye4293/linkinfra-web`，没有推送）: 新增 `lib/oauth-login-payload.ts` 组装请求体并判断邮箱是否已验证（谷歌取 ID token 的 `email_verified`，GitHub 用登录拿到的 access token 查 `/user/emails`），`auth.config.ts` 的两个分支改用它；新增 `pnpm test:oauth-login`。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过，`controller` 和 `model` 另外带 `-race` 跑过。新测试先在未修改的代码上复现问题（同一账号登录三次建出 3 个用户、发 3 份赠额）。后端变异检查 45 处、前端 17 处，对应测试全部失败。本地联调：仓库外的临时 SQLite 库上先后运行 `v0.1.47` 和修复版两个二进制，新旧两种前端请求体的四种组合、认领、软删除多余账号、回滚，结果见计划文档。前端 `tsc --noEmit`、`next build`、`test:oauth-login`（12 项）通过。
- **没有验证的部分**: 真实的谷歌和 GitHub 登录全流程（需要线上的 OAuth 凭据）；真实的 PostgreSQL / MySQL；多实例和滚动升级；线上有多少受影响的账号。
- **发布注意**: 线上后端是 `v0.1.47`（2026-11-29 用 `/api/status` 核对），本次基于 `v0.1.48`，上线会连同 `v0.1.48` 一起。先发布前端（对旧后端没有行为变化），再升级后端；顺序反了时 OAuth 登录会被拒绝直到前端发布，不会产生错误数据。上线后让受影响的用户登录一次确认回到原账号，再从后台删除多余的账号。
- **关联计划**: `docs/plans/2026-11-29-oauth-provider-account-id.md`

## 2026-11-26

### release: v0.1.48 令牌的来源路由与 provider 互通规则
- **分支**: `main`（自 `token-provider-routing` 快进合并）
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/releases/v0.1.48-token-provider-routing.md`
- **说明**: 发布令牌的来源路由（API key 上选择使用哪些上游来源、先后顺序、只用选中的、永不使用的）和 provider 互通规则（管理员声明哪些 provider 之间可以互相重试）。新增 `tokens.provider_routing` 列，由主节点的 AutoMigrate 创建。包含 8 个提交，从 `3969e5c` 到 `00efe1f`。没有数据迁移。
- **验证**: 见发布文档。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

### fix(provider): 重试范围里有多个来源时，降档规则按来源分别计算
- **分支**: `token-provider-routing`
- **类型**: fix / test / docs
- **涉及文件**: `model/channel_select.go`、`model/cache.go`；测试 `model/provider_interop_select_test.go`、`router/provider_interop_test.go`；`docs/token-provider-routing.md`、`docs/plans/2026-11-25-token-provider-routing.md`、`docs/CHANGELOG.md`
- **说明**: 互通规则让重试可以换到别的 provider，而几个来源通常配在同一优先级。此前降档规则对所有失败渠道一起计算：首选失败后同档只再补一次，若随机到同一个来源就降到更低优先级，其他来源同档的渠道轮不到——全链路测试里三个来源同档时只试到两个渠道就停了。现在重试范围里有多个来源时（互通规则扩大范围，不管令牌有没有设置路由），已失败的渠道按来源分开汇总，一个来源每失败一次就只限制它自己的渠道，其他来源同一优先级的渠道照常可用。范围只有一个来源时仍是一起计算，与引入来源路由之前完全相同；令牌的 `order` 分层（换到下一个来源时从它的最高档开始）不变。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过；改动涉及的六个包另外带 `-race` 跑过。新增测试：三个来源同档各两个渠道时六个渠道全部会被尝试；同一来源每失败一次降一档；令牌只设 `ignore` 和 `only` 关闭时的后备层里同样按来源计算；没有互通规则时行为不变。全链路测试补了同档场景（六次尝试覆盖全部渠道、唯一健康的渠道总能被重试到）。变异检查 12 处（降档上界、补重试次数、最低优先级取反、来源不分开统计、层内/多层/单层分支、接线开关、原行为分支等），对应测试全部失败。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

### docs(token): 记录来源路由的前端改动与本地联调结果
- **分支**: `token-provider-routing`（后端）；前端 `ye4293/linkinfra-web` 的同名分支
- **类型**: docs
- **涉及文件**: `docs/CHANGELOG.md`、`docs/token-provider-routing.md`、`docs/plans/2026-11-25-token-provider-routing.md`、`CLAUDE.md`
- **前端改动**（三个提交，都没有推送）: `1f231de` API key 表单增加 Provider routing 区域（可拖动排序的来源列表、Only selected providers 开关、Ignore providers 多选，提示按当前设置哪些模型不可用，中文文案在 `locales/interface-zh.json`）；`9d0a533` 模型设置页增加 Provider interop rules 编辑器（从渠道上已有的 provider 里选，标出没有渠道或没有启用渠道的名字，保存时显示后端的校验信息）；`c30027a` 日志页增加 Source 列。类型检查、`next build` 和 `test:provider-routing`（5 项）通过；ESLint 在本次新增和修改的代码上没有报错，`modelSettingPage.tsx` 里有 2 处 `react/no-unescaped-entities` 报错是 `main` 上原有的，没有动。
- **本地联调**: 全新的临时 SQLite 库（`NODE_TYPE=master`，`provider_routing` 列由主节点自动创建）、本地模拟上游（每个渠道记录被请求的先后）、`RetryTimes=6`，Claude 的三个来源各两个渠道并配了一条互通规则。按计划里的示例表逐行实测，首选和重试的去向与表一致：不设置时按管理员的优先级在三个来源之间重试；`order=[vertex]` 先用完 vertex 再到其余来源；`order=[vertex,anthropic]` 加 `only` 不会到 aws；`order=[vertex]` 加 `only` 只在 vertex 内；`ignore=[aws]` 时 aws 即使是唯一健康的来源也不使用；没有规则的模型只在首选渠道的 provider 内重试；路由之内没有这个模型时返回 503 并说明原因。浏览器（无头 Chrome）走查：创建带路由的 key（键盘和鼠标拖动排序、Only、Ignore）、保存后核对库里的内容、编辑、清空、中文界面；互通规则的添加、后端校验报错、保存、调整先后、删除、刷新后仍在；普通用户在日志页核对来源。
- **没有验证的部分**: 真实上游之间的互通性；真实的 PostgreSQL / MySQL（测试和联调用的都是 SQLite）；多实例和滚动发布；移动端宽度下的布局、Safari 和 Firefox；线上部署。加列时预编译语句可能报错的说法是按 GORM 和 PostgreSQL 的行为推断的，没有复现过，文档里已经注明。
- **发布注意**: 后端全部实例升级之后再发布前端。新前端遇到还没有升级的后端时，Provider routing 区域不显示（拿不到来源列表），保存令牌也不带这个字段；这一点用 `main` 上的后端实测过，创建和编辑令牌、日志页、模型设置页都正常。反过来，旧前端遇到新后端时会把读到的 `provider_routing` 原样带回来，后端按没有修改处理（有接口测试）。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

### fix(relay): 跨 provider 重试后保留最初的错误
- **分支**: `token-provider-routing`
- **类型**: fix / test / docs
- **涉及文件**: `controller/retry_policy.go`、`controller/relay.go`；测试 `controller/provider_retry_test.go`、`router/cross_provider_error_test.go`、`router/race_on_test.go`、`router/race_off_test.go`（后三个新增）；`docs/token-provider-routing.md`、`docs/plans/2026-11-25-token-provider-routing.md`、`docs/CHANGELOG.md`
- **说明**: 计划 2.6 的第二项。互通规则让重试可以换到另一个 provider。换过去之后因为不可重试的错误停止时（常见的是那个 provider 不支持请求里的某个功能，返回 400），此前客户端只看到这个 400，看不到最初的限流或过载。现在返回首次尝试的错误，客户端可以据此稍后重试；后一个 provider 的错误保留在错误日志的重试明细里。通用、Claude、Gemini、Responses 四个重试循环的行为一致。只在重试范围被互通规则扩大、且出错的渠道与首选渠道不是同一个 provider 时生效：没有配置规则时不受影响；可重试的错误用完了渠道，仍返回最后一次的错误；不可重试的错误来自首选渠道的同一个 provider，照常返回它；Responses 请求已经开始向客户端输出之后的失败不受影响。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过；改动涉及的六个包另外带 `-race` 跑过。新增全链路测试：真实的鉴权、分发和重试循环加本地模拟上游，覆盖 systemone、chat、Claude、Gemini、Responses 五种请求和上面列出的每一种情况。变异检查 12 处（四个循环各自去掉这处行为、同一个 provider 或没有规则时也替换、其他停止原因下也替换、重试明细改错条目等），对应测试全部失败。本地联调环境里也实测了一次。
- **测试上的限制**: chat、Claude、Gemini 三个子测试在带 `-race` 运行时跳过。这三条路径在协程里处理渠道错误（`go processChannelRelayError`），协程会读全局配置，测试没有办法和它们建立同步关系，竞态检测会把之后任何测试对这些全局变量的写入报成竞争。不带 `-race` 时测试会等这些协程结束再收尾。这是原有的异步设计带来的，此前没有测试覆盖这三条失败路径。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

### feat(log): 日志列表返回请求的来源
- **分支**: `token-provider-routing`
- **类型**: feat / test / docs
- **涉及文件**: `model/log.go`、`controller/log.go`；测试 `router/log_source_test.go`（新增）、`router/count_tokens_routing_test.go`（新增，单独提交）；`docs/token-provider-routing.md`、`docs/plans/2026-11-25-token-provider-routing.md`、`docs/CHANGELOG.md`
- **说明**: 计划 2.6 的第一项。用户设置了来源路由之后，需要能核对请求实际走的是哪个来源。`/api/log/self`、`/api/log/self/search` 和管理员的 `/api/log/` 返回的每条日志增加 `source` 字段（处理这次请求的渠道的来源名）：优先用写日志时已经记录的来源，没有记录时按渠道当前的配置取，渠道已删除或与渠道无关的日志不带这个字段。不加数据库列。失败的请求记的是最后一次尝试的渠道。另外补了一个 count_tokens 接口的全链路测试，此前这条路径只在选渠函数一层测过。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过。变异检查 10 处（日志来源 7 处、count_tokens 接线 3 处），对应测试全部失败。本地联调：全新的临时 SQLite 库（`NODE_TYPE=master`）加模拟上游，用普通用户的 API key（`order=[vertex]`、`ignore=[aws]`）发三次请求，在浏览器的日志页看到来源依次是 vertex、anthropic（vertex 失败后重试）、anthropic（允许的来源全部失败），普通用户看不到渠道列。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

### feat(provider): 互通规则，重试可以在声明互通的 provider 之间进行
- **分支**: `token-provider-routing`
- **类型**: feat / test / docs
- **涉及文件**: `common/provider_interop.go`（新增）、`model/channel_provider.go`、`model/cache.go`、`model/option.go`、`middleware/distributor.go`、`service/responses_state.go`、`controller/channel.go`、`router/api-router.go`；测试 `common/provider_interop_test.go`、`model/provider_interop_select_test.go`、`router/provider_interop_test.go`（均新增）、`router/token_provider_routing_test.go`、`service/responses_state_test.go`、`middleware/distributor_headers_test.go`；`docs/token-provider-routing.md`（新增）、`docs/channel-provider.md`、`docs/plans/2026-11-25-token-provider-routing.md`、`docs/CHANGELOG.md`
- **说明**: 计划第 5 节的第 3 步。新增系统设置 `ProviderInteropRules`（JSON 数组，每条规则是模型名正则加一组 provider）。首选渠道确定后，模型和它的 provider 命中规则时，本次请求的重试范围从这一个 provider 扩大为规则里的一组；重试候选是这个范围与令牌路由的交集。带历史状态或 `X-Linkinfra-Provider` 的 Responses 请求不扩大，没有填 provider 的渠道不参与。范围扩大时，Responses 状态的来源记录实际处理请求的渠道的 provider。新增 `GET /api/channel/providers`（管理员），返回渠道上填写过的 provider 和渠道数。没有配置规则时，重试范围和状态记录与之前相同。
- **与计划的出入**: 状态来源只在重试范围被规则扩大时才改为记录实际渠道的 provider。计划里写的是一律改，实现时发现首选渠道没有填 provider、重试到了填了 provider 的渠道时两者不同，一律改会改变没有规则时的行为。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过。新增一个全链路测试：真实的鉴权、分发和重试循环，每个渠道一个本地模拟上游并记录被请求的先后，对照计划里的示例表逐行核对首选和失败重试的去向（包括没有规则时不跨 provider、被忽略的来源即使唯一健康也不使用、重试次数限制）。变异检查 35 处（规则的解析与匹配、范围是否生效、历史状态不扩大、降档按来源分别计算、状态来源记录、保存校验等），对应测试全部失败。没有验证的部分：真实上游之间的互通性（规则只声明可以重试，是否真的互通由管理员确认）、多实例下规则按同步周期生效、前端编辑器（还没改）。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

### feat(token): 令牌的来源路由（路由存储、选渠、缓存与接口）
- **分支**: `token-provider-routing`
- **类型**: feat / fix / test
- **涉及文件**: `model/token_provider_routing.go`（新增）、`model/channel_select.go`（新增）、`model/channel_provider.go`、`model/cache.go`、`model/token.go`、`middleware/auth.go`、`middleware/distributor.go`、`service/channel_affinity.go`、`controller/token.go`、`controller/channel.go`、`router/api-router.go`；测试 `model/token_provider_routing_test.go`、`model/channel_select_test.go`、`router/token_provider_routing_test.go`（均新增）、`controller/provider_retry_test.go`；`docs/plans/2026-11-25-token-provider-routing.md`（新增）、`docs/CHANGELOG.md`
- **说明**: 计划第 5 节的第 2 步。令牌新增 `provider_routing`（`order` / `only` / `ignore`），用户可以决定 API key 使用哪些来源、先后顺序和永不使用的来源。选渠函数按令牌的来源分层，层内仍按管理员的优先级和权重；首选、失败重试、`X-Response-ID` 和亲和规则命中的渠道、count_tokens 都遵守路由。路由之内没有可用渠道时返回 503 并说明原因，Responses 历史要求的 provider 被路由排除时返回 409，都不换到路由之外的来源。新增 `GET /api/token/sources`，返回当前用户等级下可用的来源和模型。没有设置路由的令牌，选渠和重试与之前一致。
- **对现有行为的影响**:
  - 更新和删除令牌后清除令牌缓存，禁用令牌、修改额度也立即生效（此前最长延迟一个同步周期）。缓存 key 换成 `token:v2:<key>`，不读旧版本实例写的缓存。
  - 渠道 provider 的读取只看 `config.provider`，不再因为 config 的其他字段写错而被当成没填；保存渠道时拒绝不是字符串或超过 128 个字符的 provider。
  - 令牌接口返回的数据多了 `provider_routing` 字段。
  - 设置了路由的令牌，亲和缓存的 key 带令牌 ID；没有设置路由的令牌 key 不变。
- **数据库**: `tokens` 表新增可空列 `provider_routing`（TEXT），主节点启动时自动加列。列还不存在时，读取令牌、创建和更新没有设置路由的令牌都照常工作，只有保存路由会报错。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./... -count=1`（27 个包）通过。变异检查 51 处（去掉 ignore / only 过滤、分层、与重试范围取交集、缓存 key 和清缓存、亲和 key、豁免路径、保存校验等），在仓库外生成源文件副本用 `go test -overlay` 套上去，对应测试全部失败；第一轮有 1 处存活（`null` 直接传入解析函数），已补断言。没有验证的部分：真实 PostgreSQL / MySQL 上的加列和读写（测试用的是 SQLite）、多实例滚动发布、浏览器里的表单（前端还没改）。
- **关联计划**: `docs/plans/2026-11-25-token-provider-routing.md`

## 2026-11-13

### fix(responses): 兼容 Redis Cluster 的状态读取
- **分支**: `main`
- **类型**: fix / test
- **涉及文件**: `service/responses_state_store.go`、`service/responses_state_test.go`、`common/redistest/redistest.go`、`docs/CHANGELOG.md`
- **说明**: Redis Cluster 不支持跨 slot 的 `MGET`，导致 Responses 历史状态读取被包装成 `Responses state cache unavailable` 并返回 409。改为逐 key 读取和刷新 TTL，并补充多 key 回归测试。
- **验证**: `go build ./...`、`go vet ./...`、`go test ./...` 全部通过；在 `jsy-1` 的 Redis 端点确认 `cluster_enabled:1` 且原请求复现 `CROSSSLOT`。

## 2026-11-12

### release: v0.1.47 等级改为四档（代码部分）
- **分支**: `main`
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/releases/v0.1.47-tier-rename.md`（新增）
- **说明**: 用户要求推送后端并打 tag 触发镜像更新。推送前确认远端最新版本为 v0.1.46、`origin/main` 仍是 `b7f6c2b`，发布 v0.1.47。包含等级不再写死 Lv1–Lv6 的代码改动，以及迁移、回滚脚本和上线手册（`b6c41a7`）。没有数据库结构变更，前端不用改。这次发布不执行数据迁移：迁移要等全部实例升级之后单独进行，时间由用户通知。复核结论、验证结果、没有验证的部分和上线注意见 `docs/releases/v0.1.47-tier-rename.md`。沿用现有双架构镜像发布流程。
- **验证**: Go 代码（`b6c41a7`）已通过编译、静态检查、全量测试（27 个包）和 linux 交叉编译；PGlite 验证 40 个场景通过；迁移和回滚在线上库各演练一次，均以 `ROLLBACK` 结束，演练前后数据一致。本提交只更新版本号和发布记录。
- **关联计划**: `docs/plans/2026-11-12-tier-rename.md`

### docs(tiers): 复核实现并在线上库演练迁移与回滚
- **分支**: `worktree-tier-rename`
- **类型**: docs / test
- **涉及文件**: `scripts/migrations/2026-11-12-tier-rename.pg.md`、`docs/plans/2026-11-12-tier-rename.md`、`docs/CHANGELOG.md`
- **说明**: 下面两条记录的实现由 Codex（gpt-6-astra）完成，这一条记录之后的复核和演练结果。第一轮复核发现迁移报告在真实数据量下会逐行输出数万条、回滚在恢复流量后几乎必然中止，连同用户新确认的 Enterprise 渠道规则一起退回，第二轮已改。线上库没有独立副本，经用户同意，在线上库做了只读检查和两次以 `ROLLBACK` 结束的演练。数据迁移尚未执行，代码尚未推送。
- **验证**: 两轮之后各自重跑 `go build ./...`、`go vet ./...`、全量 `go test ./... -count=1`（27 个包）通过；`node scripts/verify-tier-rename.pg.cjs` 40 个场景通过。把线上导出的分组相关数据装进 PGlite，按线上的表结构重放：演练不留改动，迁移后回滚完全复原，提交结果符合预期（Enterprise 与 Scale 的渠道和模型完全相同），重复执行提示已迁移，提交回滚后数据复原。线上：先用一个空事务确认整份文件在同一个事务里、在主节点上执行；只跑迁移约 3 秒，迁移后立刻回滚约 5 秒，脚本内断言全部通过；演练前后五处数据的指纹、序列值、表的数量一致，回滚后的指纹和开始时一致。没有验证的部分：真实提交后的 Redis 清理和实例重启、多实例并发、AutoMigrate 在 PostgreSQL 上的 DDL。
- **关联计划**: `docs/plans/2026-11-12-tier-rename.md`

### fix(tiers): 补齐 Enterprise 渠道继承并支持恢复流量后的回滚
- **分支**: `worktree-tier-rename`
- **类型**: fix / test / docs
- **涉及文件**: `scripts/migrations/2026-11-12-tier-rename.pg.sql`、`scripts/migrations/2026-11-12-tier-rename.rollback.pg.sql`、`scripts/verify-tier-rename.pg.cjs`、`scripts/migrations/2026-11-12-tier-rename.pg.md`、`model/user_level_preview.go`、`model/user_level_preview_test.go`、`docs/plans/2026-11-12-tier-rename.md`、`docs/CHANGELOG.md`、`CLAUDE.md`。
- **说明**: 用户已确认按等级名合并、不降级，并让 Enterprise 拥有 Scale 的全部渠道。迁移增加可关闭的 inherits 参数，对渠道列表和 abilities 同步应用继承；多条关系使用传递闭包，补齐后再检查列表长度。报告按原/新列表汇总渠道数、启用数和最多 5 个示例，每个新档汇总 abilities 的合并前后及继承新增行数。预览列宽按实际字符串的最大字符数计算。保留默认旧门槛下 Lv1–Lv5 容量不变的说明，并明确门槛被改过的库会重新分档，发布代码后、迁移前可能变大，用户已接受。
- **回滚**: 未改组用户恢复原快照；新注册/已改组用户使用可校验的反向映射，报告总数和前 50 个 ID；自定义组不动。旧 abilities 恢复当前对应新行的 enabled/priority，结构变化才中止并列前 20 个渠道 ID。四档配置与倍率调整不再阻止回滚，先报告当前值再恢复旧档，自定义倍率保留当前值；配置缺失、旧 key 或 ID 冲突仍中止。两份 SQL 在 DO 开头拒绝只读节点，保留原事务形态和 SHARE ROW EXCLUSIVE 锁。手册同步说明整份客户端请求及迁移确认前不编辑渠道。
- **验证**: 沿用指定 GOTMPDIR/TMP/TEMP、`GOPROXY=off`、`GOSUMDB=off`、`GOFLAGS=-buildvcs=false`。依次执行 `go build ./...`、`go vet ./...`、`go test ./model ./controller -count=1` 全部通过；第三方 SQLite C 编译器的既有警告未影响退出码。本轮未重跑全量 Go 测试，上一轮全量结果保持不变。`node scripts/verify-tier-rename.pg.cjs C:/Users/brows/AppData/Local/Temp/tier-rename-codex/pglite` 最终 40 个场景通过（1453 条测试 NOTICE）；虚构批量渠道用例只输出 29 条迁移 NOTICE，低于 100 条上限。覆盖继承关闭/链式/环状、端点校验、继承后超长、反向映射、注册/升档/启停/优先级/价格变更回滚、结构及配置冲突、报告 ID 上限、演练无改动、幂等和手册全部 SQL。第一次运行读到了启动时的旧版手册查询，产生继承行差异；重新加载最终文件后全部通过。`node --check`、gofmt、SQL 禁令扫描、事务形态/锁/只读检查位置及 `git diff --check` 通过。只读节点用条件替换测试中止分支；未连接生产库或 Redis，未验证真实代理路由、多实例或生产规模锁等待。未提交、未推送，仓库中未记录生产统计数字。
- **关联计划**: `docs/plans/2026-11-12-tier-rename.md`

### refactor(tiers): 兼容旧等级并提供四档迁移与快照回滚
- **分支**: `worktree-tier-rename`
- **类型**: refactor / fix / docs
- **涉及文件**: `common/group-ratio.go`、`model/group_config.go`、`model/user.go`、`model/user_level_preview.go`、`controller/fileGo.go`、`controller/group.go`、`relay/channel/flux/adaptor.go`；测试 `model/group_config_test.go`、`model/user_default_group_test.go`（新增）、`controller/tier_test.go`（新增）；`scripts/migrations/2026-11-12-tier-rename.pg.sql`、`scripts/migrations/2026-11-12-tier-rename.rollback.pg.sql`、`scripts/migrations/2026-11-12-tier-rename.pg.md`、`scripts/verify-tier-rename.pg.cjs`（均新增）；`docs/plans/2026-11-12-tier-rename.md`（新增）、`docs/CHANGELOG.md`、`CLAUDE.md`。
- **说明**: 全新部署默认 Start / Build / Scale / Enterprise，门槛 $0 / $50 / $300 / $1000；旧库在迁移前按原配置运行。创建用户与 Flux 兜底按配置选择入门档，保留 users.group 原 tag，钩子查询使用创建事务及保存点；分组列表按配置排序，预览列宽支持完整 key。文件容量改为按升级门槛分档，默认旧门槛下 Lv1–Lv5 不变；门槛被改过的库，旧等级的上限会按各自的门槛重新分档，发布代码后、迁移前可能变大，用户已接受。Lv6 从一律拒绝变为 2GB，未知分组从一律拒绝变为 100MB。
- **迁移与回滚**: 参数化旧 key 映射、四档门槛、折扣/返现继承及覆盖；单事务、锁与超时、默认 `ROLLBACK`、九张快照、混合 key/渠道长度检查、前后报告及人数/ability 集合等断言。保留历史返现与日志、自定义分组；默认继承折扣会涨价时中止。为保证演练不消耗序列，配置先删旧行再复用继承源 ID 插入，源缺失时使用未占用负 ID。用户已确认按等级名合并、不降级；Enterprise 的渠道继承和恢复流量后的回滚行为见第二轮记录。上线手册包含缺失 GroupRatio 的发布前补齐、停服建议、缓存清理、提交后核对和在线迁移旧 key 写回的修正办法；后台折扣和返现由用户另行配置。
- **验证**: 使用指定 GOTMPDIR/TMP/TEMP，设置 `GOPROXY=off`、`GOSUMDB=off`。针对性 `go test ./model ./controller -run 'Test(DefaultGroup|UserDefaultGroup|InitGroupConfigs|FileCapacity|GetGroups)' -count=1 -timeout=60s` 通过。首次 `go build ./...` 因读取 VCS 状态失败（exit 128）中止，随后设置 `GOFLAGS=-buildvcs=false`，依次运行 `go build ./...`、`go vet ./...`、`go test ./...` 全部通过；第三方 SQLite C 编译器有既有警告，未影响退出码。`node scripts/verify-tier-rename.pg.cjs C:/Users/brows/AppData/Local/Temp/tier-rename-codex/pglite` 最终 22 个场景通过（711 条 NOTICE），覆盖迁移/回滚演练无变更、序列与默认值、倍率有无及不一致、两种 quota 单位、幂等、五处混合 key、超长、保护性回滚中止及手册全部 SQL。SQL 禁令扫描、运行路径旧 key 扫描、`git diff --check` 通过。未连接生产库/Redis，未运行真实多实例及生产规模验证；没有提交或推送。
- **关联计划**: `docs/plans/2026-11-12-tier-rename.md`

### release: v0.1.46 发布渠道计费标签
- **分支**: `main`
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/releases/v0.1.46-billing-tag.md`（新增）
- **说明**: 用户要求代码审查确认无误后推送前后端、后端打 tag 触发镜像更新。推送前确认远端最新版本为 v0.1.45、`origin/main` 仍是 `41dc4ad`，发布 v0.1.46。包含渠道计费标签与按标签的用户折扣（`31751d1`）、按来源的 24 小时消耗（`88f28bb`），以及两轮审查的修复和补充测试（`f1ca094`、`26ac5f9`、`9f91af3`、`0fdaec1`）。无数据库迁移。前端 `ye4293/linkinfra-web` 同时推送到 `main`（`054c0ff`、`a037efa`、`93e19e6`、`08f852e`、`3f69c41`）。推送前另用 Codex（`gpt-6-astra`）对前后端相对线上版本的全部改动各做了一次独立审查：后端没有发现问题；前端指出的 Safari 输入法回车会误触发批量设置，已在 `3f69c41` 修复并经复审通过。审查结论、验证结果、没有验证的部分和上线注意见 `docs/releases/v0.1.46-billing-tag.md`。沿用现有双架构镜像发布流程。
- **验证**: 最终 Go 代码（`0fdaec1`）已通过编译、静态检查、全量测试、race 检测和 linux 交叉编译；推送前在同一提交上重跑编译、静态检查和全量测试（27 个包）通过，前端在最终提交 `3f69c41` 上重跑类型检查、ESLint（0 error）、`next build` 和 `test:channel-ratios`（8 项）通过。本提交仅更新版本号和发布记录。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

### fix(billing): 按第二轮复核收紧折扣校验并补测试
- **分支**: `release/billing-tag-v0.1.46`
- **类型**: fix / test / docs
- **涉及文件**: `model/channel_billing_tag.go`、`controller/user.go`、`model/dashboard_stats.go`、`common/redistest/redistest.go`（新增，只被测试引用）；测试 `model/channel_billing_tag_test.go`、`model/user_channel_ratios_cache_test.go`、`model/dashboard_stats_test.go`、`controller/billing_tag_visibility_test.go`；文档 `docs/billing-tag.md`、`docs/plans/2026-11-11-billing-tag-user-discount.md`、`CLAUDE.md`
- **说明**: 发布前审查的修复提交是审查之后新写的代码，所以又单独复核了一轮。复核没有发现会把折扣算错的问题，指出的几处在这里修掉：
  - 保存用户时 `channel_ratios` 的 key 只能是渠道类型（正整数）或 `tag:<标签>`。原先漏写 `tag:` 前缀的标签名（如 `{"vertex-claude":0.85}`）和 `" 48"`、`"48.0"`、`"0"` 这类 key 能保存，计费时被忽略，填的折扣不生效也没有任何提示；内容是 JSON 的 `null` 也能保存。现在都在保存时拒绝，报错里带上出问题的 key。解析时不大于 0 的渠道类型 key 不再带进缓存和 `/api/user/self` 的返回值。
  - `PUT /api/user/` 里 `channel_ratios` 的值是 `null` 时按没有提交处理，原先会清空已有折扣。判为没有提交时同时清掉请求体里解析出的值：`User.Update()` 按非零字段更新，同一个 key 出现两次、后一次是 `null` 时，先解析出的值原本会绕过校验直接写库，并且不清缓存。
  - 来源统计查询失败时，缺了来源的那份总览不再写入缓存（返回的 `cached_until` 等于 `end_timestamp`），下一次请求重新查询。原先会缓存 10 分钟，文档写的却是“只是这一次没有来源列表”。
  - 各包测试共用的内存假 Redis 提到 `common/redistest`（只被 `_test.go` 引用，不进二进制）。补上三处原先改坏了测试也照样通过的行为：保存折扣后清除新旧两个缓存 key、`channel_ratios` 字段名不区分大小写、折扣缓存带过期时间。
  - `docs/billing-tag.md` 补充 `PUT /api/user/` 的新规则、来源统计失败时不缓存，以及“滚动发布期间不要修改用户折扣”：旧版本实例保存时清不到新版本的缓存 key，新版本实例最长陈旧一个 `SYNC_FREQUENCY`。
- **验证**: 12 个变异体（逐处去掉上面的一段行为，用 `go test -overlay` 套上）全部被对应的断言发现。`go build ./...`、`go vet ./...`、全量 `go test ./... -count=1`（27 个包）、model 等八个包的 race 检测、linux/amd64 和 linux/arm64 交叉编译与 vet 通过。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

### test(billing): 补上变异检查发现的测试缺口
- **分支**: `release/billing-tag-v0.1.46`
- **类型**: test
- **涉及文件**: `model/channel_billing_tag_test.go`、`controller/billing_tag_visibility_test.go`、`controller/dashboard_source_test.go`、`router/billing_tag_test.go`、`relay/controller/billing_tag_details_test.go`（新增）
- **说明**: 发布前审查的补漏扫描做了变异检查（逐处去掉一段行为，看现有测试能否发现），找到几处没有测试守住的行为。这里只补断言，不改业务代码：
  - 解析 `channel_ratios` 时按 key 排序。去掉排序后，同一标签只有非规范写法、或同一渠道类型有两种写法（如 `048` 和 `48`）时，取到的折扣会随 map 遍历顺序变化。
  - 更新渠道时只在本次请求提交了 `config` 才校验标签。库里已有非法标签的渠道（历史数据或直接写库）仍可以改名、切换状态。
  - `/api/user/self` 给没有邀请码的老用户补生成邀请码时会把用户整体保存一次，这次保存不能把去掉标签项之后的折扣写回库里。
  - 文本路径（`postConsumeQuota`）和 Claude、Gemini、Responses 共用的 `enrichBillingDetailsFromContext` 在命中标签折扣时写 `billing_tag`。原先三处写入点里只有 System One 有测试。
  - 管理员总览接口给来源消耗补展示名。原先只测了辅助函数，没有测接口确实调用了它。
- **验证**: 每条新断言先在仓库外用 `go test -overlay` 套上对应的变异体确认会失败（6 个变异体全部被发现），再在未改动的代码上确认通过；此前重排过用例的 `middleware/distributor_billing_tag_test.go` 也用“无标签渠道不清除上一渠道标签”的变异体确认能发现。`go build ./...`、`go vet ./...` 通过。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

### fix(billing): 发布前代码审查的修复
- **分支**: `release/billing-tag-v0.1.46`
- **类型**: fix / test / docs
- **涉及文件**: `model/channel_billing_tag.go`、`model/cache.go`、`model/user.go`、`model/dashboard_stats.go`、`middleware/distributor.go`、`relay/util/ratio.go`、`relay/util/relay_meta.go`、`relay/controller/helper.go`、`relay/controller/systemone_billing.go`、`controller/user.go`、`controller/log.go`；测试 `model/channel_billing_tag_test.go`、`model/user_channel_ratios_cache_test.go`、`model/dashboard_stats_test.go`、`middleware/distributor_billing_tag_test.go`、`controller/billing_tag_visibility_test.go`；文档 `docs/billing-tag.md`、`docs/plans/2026-11-11-billing-tag-user-discount.md`、`CLAUDE.md`、`AGENT.md`
- **说明**: 对 billing-tag 的改动做了多角度代码审查并逐条复核，修掉会影响计费或数据的问题：
  - 标签的读取不再依赖整份 `config` 解析成功。原先 `config` 的其他字段类型不对时（例如 Vertex 区域映射被存成字符串），渠道照常转发，标签却被当成未配置，标签折扣和按标签的统计静默失效。
  - 标签名按 ASCII 逐字节校验，个别非 ASCII 字符不再被大小写转换折叠成合法标签。
  - 用户折扣缓存改用新的 Redis key `user_channel_ratios:v2:<用户 id>`。旧版本实例写入的缓存不含标签折扣（只配了标签折扣的用户被写成空串），沿用旧 key 时新版本读到会让标签折扣在缓存有效期内失效。
  - 保存用户时校验 `channel_ratios`：有一项的值不是数字会让计费侧整份作废（渠道类型折扣一起失效），标签名不合法的项永远不会命中，现在都在保存时拒绝。请求里不带 `channel_ratios` 字段时不再清空已有折扣。
  - `/api/user/self` 用计费的同一个解析器，只输出渠道类型折扣。原先在原文里找 `tag:` 字样，key 用 JSON 转义书写时标签名会返回给用户本人。
  - 用户日志去掉 `billing_tag` 时只处理计费明细段，并覆盖 JSON 格式里平铺和 `billing_details` 两种写法。
  - 来源统计的查询失败时只记日志，总览原有的统计照常返回。
  - 同步选渠和异步结算共用 `model.ResolveUserChannelRatio`；删除 `model/user.go` 里只认渠道类型、没有调用方的三个旧方法；`RelayMeta` 上记录命中标签的字段改名为 `MatchedBillingTag`。
  - 审查确认、本次不改的既有行为写入 `docs/billing-tag.md` 的“适用范围”“日志”“统计”和“上线注意”。
- **验证**: 全量 `go test ./... -count=1`、`go build ./...`、`go vet ./...` 和 model、middleware、controller、relay/util、relay/controller、relay/helper、router、service 八个包的 race 检测通过。新增测试覆盖：Redis 开启时不读旧版本的缓存、清缓存时新旧 key 一起删除；`config` 区域映射写坏时标签照常生效；转义写法的标签 key 不返回给用户；非数字折扣和非法标签名在保存时被拒绝；局部更新不清空折扣；来源统计失败时总览照常返回。本地隔离环境复验：浏览器走查 40 项、逐键输入 6 项、折扣编辑器与接口校验 18 项全部通过。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

### fix(billing): 保存渠道时拒绝非字符串的计费标签
- **分支**: `release/billing-tag-v0.1.46`
- **类型**: fix
- **涉及文件**: `model/channel_billing_tag.go`、`model/channel_billing_tag_test.go`、`router/billing_tag_test.go`、`docs/billing-tag.md`
- **说明**: 发布前代码审查发现：渠道 `config` 里的 `billing_tag` 不是字符串（如 `123`）时，整个 config 解析报错，原先的校验把它当成没有标签放行，保存后该渠道的 Provider 也读不出来。现在校验单独取出 `billing_tag` 判断，非字符串在保存时拒绝。前端表单只提交字符串，这个问题只影响直接调用管理 API 的情况。
- **验证**: 新增的路由断言在修复前的实现上失败（`{"billing_tag":123}` 被放行），修复后通过；`go build ./...`、`go vet ./...` 通过。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

### feat(web): 计费标签前端与本地联调验证
- **分支**: `billing-tag`（前端仓库 `linkinfra-web` 的同名分支，提交 `054c0ff`、`a037efa`）
- **类型**: feat / fix / docs
- **涉及文件**: 前端 `sections/channel/channel-form.tsx`、`sections/user/channel-ratios-editor.tsx`、`sections/user/user-form.tsx`、`lib/channel-ratios.ts`、`app/api/channel/billing_tags/route.ts`、`sections/log/tables/`、`sections/overview/source-usage.tsx`、`sections/overview/view/overview.tsx`、`lib/types/dashboard.ts`、`locales/`、`scripts/test-channel-ratios.cjs`、`docs/releases/2026-11-12-billing-tag.md`；本仓库 `docs/billing-tag.md`、`docs/plans/2026-11-11-billing-tag-user-discount.md`、`CLAUDE.md`
- **说明**: 前端补齐计费标签的界面：渠道表单的 Billing Tag 输入框、编辑用户页的 Billing-Tag Discount 区、管理员日志明细里命中的标签、总览页的 Usage by source 卡片。折扣编辑器改为直接读写整个 `channel_ratios` 对象，顺带修复两个问题：打开折扣页签后点 Save 不发请求（在改动前的版本上用浏览器复现），以及选中旧值再逐键输入新值会拼错。本仓库只改文档：`docs/billing-tag.md` 补充清除标签的做法（通过 API 更新渠道时 `config` 传空字符串不生效，这是既有行为，本次未改）和未使用标签的处理；`CLAUDE.md` 的错误处理模式下新增教训记录（本地起后端做联调要带 `NODE_TYPE=master` 才会建表）。无 Go 代码改动。
- **验证**: 前端 TypeScript 类型检查、Next.js 生产构建、`node --test scripts/test-channel-ratios.cjs`（6 项）通过。本地隔离环境（本分支后端二进制、临时 SQLite 库、模拟上游、前端生产构建）用 Chrome 走查 40 项全部通过：同为 OpenAI 类型的两个渠道分别打标签后按各自的折扣计费（0.7 / 0.85），首选渠道失败后重试到无标签渠道并按渠道类型折扣计费（0.9），扣费额与基准价 × 折扣一致；用户接口不返回标签；`source_stats` 与日志按渠道汇总一致；在表单里清空标签后回落到渠道类型折扣。折扣输入框逐键输入 6 个场景通过。未用真实 Vertex AI 渠道联调，未部署。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

## 2026-11-11

### feat(dashboard): 管理员总览增加按来源的 24 小时消耗
- **分支**: `billing-tag`
- **类型**: feat
- **涉及文件**: `model/dashboard_stats.go`、`controller/dashboard.go`、`controller/model.go` 及对应测试、`docs/billing-tag.md`
- **说明**: `/api/dashboard/stats` 的管理员结果新增 `source_stats`。先按 `channel_id` 聚合日志，再在内存里归组：打了计费标签的渠道按标签归组（跨渠道类型合并），其余按渠道类型归组，已删除的渠道合并为一项；按消耗降序返回所有有消耗的来源。覆盖文本、图片、视频、音频全部消费日志，不改 `logs` 表；归组依据是渠道当前的配置，不是历史快照。用户视图不返回。
- **验证**: `go build ./...`、`go vet ./...`、全量 `go test ./... -count=1` 通过。新增测试覆盖标签跨类型合并、无标签按类型归组、已删除渠道、无消耗与无渠道日志排除、24 小时窗口、缓存副本不被调用方修改、用户视图不返回，以及渠道类型展示名和返回字段。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`

### feat(billing): 渠道计费标签与按标签的用户折扣
- **分支**: `billing-tag`
- **类型**: feat
- **涉及文件**: `model/channel.go`、`model/channel_billing_tag.go`、`model/cache.go`、`middleware/distributor.go`、`relay/util/ratio.go`、`relay/util/relay_meta.go`、`relay/controller/helper.go`、`relay/controller/systemone_billing.go`、`controller/channel.go`、`controller/log.go`、`controller/user.go`、`router/api-router.go` 及对应测试、`docs/billing-tag.md`
- **说明**: 渠道 `config` 新增可选的 `billing_tag`，用户折扣（`users.channel_ratios`）新增 `tag:<标签>` 项。渠道有标签且用户配置了该标签时用标签折扣，否则回落到渠道类型折扣，再否则 1.0；标签折扣覆盖类型折扣，计费公式不变。同一渠道类型下的不同渠道（如 Vertex AI 的 Gemini 与 Claude）可以对同一用户设置不同折扣。标签不参与选渠、重试和 Provider 状态绑定，重试换渠道后折扣随最终渠道变化。新增 `GET /api/channel/billing_tags`；非法标签在保存渠道时被拒绝；命中标签折扣时计费明细带 `billing_tag`，用户查询自己的日志和资料时不返回标签。无数据库迁移。
- **验证**: `go build ./...`、`go vet ./...`、全量 `go test ./... -count=1` 通过。新增测试覆盖标签规范化、`channel_ratios` 解析与取值顺序、缓存内容保留两类 key、同步与异步结算取值一致、同一请求换渠道后折扣和标签随之切换，以及从管理 API 建渠道到跨渠道重试的完整路由（两个渠道均未配置 Provider）。
- **关联计划**: `docs/plans/2026-11-11-billing-tag-user-discount.md`
- **使用说明**: `docs/billing-tag.md`

## 2026-11-07

### release: v0.1.45 发布 Provider 分档重试修复
- **分支**: `main`
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`
- **说明**: 用户授权提交推送并打 tag 触发镜像更新。fetch 后确认远端最新版本为 v0.1.44，发布 v0.1.45，包含最高档补重试一次后逐档降级的修复（`2528f2f`、`b30925f`）。沿用现有双架构镜像发布流程，无数据库迁移。
- **验证**: 最终 Go 代码已通过全量测试、编译、静态检查及差异检查；本提交仅更新版本和发布记录。

### fix(retry): Provider 在最高档补重试一次后逐档降级
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `model/cache.go`、`controller/provider_retry_test.go`、`docs/CHANGELOG.md`
- **说明**: 修复同优先级渠道较多时，Provider 请求持续在同档重试、低优先级无法获得重试机会的问题。按用户明确的规则，首次失败后在原最高档的其他可用渠道补重试一次，仍失败则逐档下降，例如 `100 → 100 → 80 → 60`；同档无可用渠道时直接降级，没有更低档时停止，不返回高档、不循环已失败渠道。以失败历史最低优先级定位进度，兼容失败渠道被自动禁用；首次选渠、未配置 Provider 和 Responses 原渠道/Key 绑定行为保持不变。
- **验证**: 回归测试覆盖最高档多个候选仅补重试一次、逐档下降、没有低档时停止、自动禁用及 Provider/原渠道边界；修正前实现无法通过新增顺序断言。`go test ./... -count=1 -timeout 5m`、`go build ./...`、`go vet ./...`、`git diff --check` 通过。未部署或调用真实上游。

## 2026-10-23

### fix(responses): 补填 Provider 后保留已有会话续接
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `service/responses_state.go`、`service/responses_state_test.go`、`controller/responses_state_routing_test.go`、`docs/channel-provider.md`、`docs/plans/2026-10-22-responses-prelude-retry.md`、`docs/CHANGELOG.md`
- **说明**: 混合新旧状态或显式指定 Provider 时，核对原渠道当前 Provider 和原 Key 指纹，允许从空 Provider 补填后的旧会话继续使用；保持原渠道/Key 绑定，不改写共享索引，不放宽非空 Provider 冲突保护。
- **验证**: 全量测试通过；完整检查及发布结果见 `docs/releases/v0.1.44-responses-state.md`。
- **关联计划**: `docs/plans/2026-10-22-responses-prelude-retry.md`

### release: v0.1.44 汇总 Responses 状态与重试修复
- **分支**: `main`
- **类型**: release / docs
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/releases/v0.1.44-responses-state.md`、`docs/plans/2026-10-22-responses-prelude-retry.md`
- **说明**: 汇总尚未发布的原渠道/原 Key 429 退避重试、客户端取消归因和 Provider 补填兼容；用户授权打包推送，fetch 后确认远端最新版本为 v0.1.43，使用 v0.1.44 触发现有双架构镜像工作流。
- **发布状态**: 具体构建结果、镜像摘要及验证边界见 `docs/releases/v0.1.44-responses-state.md`。
- **关联计划**: `docs/plans/2026-10-22-responses-prelude-retry.md`

### release: v0.1.44 发布 Provider 补填兼容与状态绑定限流重试修复
- **分支**: `main`
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`
- **说明**: 用户授权审查后打 tag 并推送 GitHub。远端最新版本已确认为 v0.1.43，发布 v0.1.44，包含 Provider 补填兼容（ff69577）、历史绑定渠道限流重试与客户端取消归因（b13f871）；tag 将触发现有多架构镜像和 GitHub Release 工作流。
- **验证**: 发布代码已通过全量测试、Responses 相关 race 测试、编译和静态检查；本提交仅更新版本与发布记录。
- **关联计划**: `docs/plans/2026-10-23-responses-provider-backfill.md`

### fix(responses): 兼容原渠道补填 Provider 后的连续会话
- **分支**: `main`
- **类型**: fix / test / review
- **涉及文件**: `service/responses_state.go`、`service/responses_state_test.go`、`controller/responses_state_routing_test.go`、`docs/channel-provider.md`、`docs/plans/2026-10-23-responses-provider-backfill.md`
- **说明**: 修复渠道从空 Provider 补填为 azure 等值后，旧状态与新状态混合导致 409 的问题。仅在原渠道当前 Provider、原 key 索引及指纹匹配时兼容空来源，仍固定原渠道/key，保留原始正文及共享索引；非空 Provider 冲突继续拒绝。
- **审查**: 未发现阻碍发布的问题。确认来源顺序不影响结果、请求头不能绕过非空 Provider 冲突、不同原渠道/key 不合并，以及禁用渠道和更换 key 不能继续使用。现有索引无法证明同一 key 背后的上游地址未改变，该限制已写入使用文档。
- **验证**: 使用 Go overlay 将生产实现替换为修复前版本，新增连续会话用例重现第二轮 409；当前实现通过，覆盖服务端引用、缓存开启、禁用渠道、更换 key 和指定其他渠道。`go test ./... -count=1 -timeout 5m`、`go test -race ./service ./controller ./relay/controller ./router -run 'TestResponses|TestThinking|TestProviderBackfill|TestRetryStays' -count=1 -timeout 5m`、`go build ./...`、`go vet ./...`、`git diff --check` 全部通过。未调用真实 Azure 上游。
- **关联计划**: `docs/plans/2026-10-23-responses-provider-backfill.md`

### fix(responses): 历史绑定渠道限流重试与客户端取消归因
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/relay.go`、`controller/retry_policy.go`、`controller/provider_retry_test.go`、`relay/channel/common.go`、`relay/controller/opeai_response.go`、`relay/helper/stream_scanner.go`、`router/responses_lifecycle_test.go`、`AGENT.md`、`docs/plans/2026-10-22-responses-prelude-retry.md`
- **说明**: 修复状态绑定渠道返回 HTTP/SSE 429 后被失败列表排除、无法进行第二次请求的问题；等待上游限流提示或指数退避后在原渠道、原 Key 重试，保持请求正文和历史资源边界。客户端取消及时停止 Responses 流上游请求，未完成流记为 client_cancelled / 499，避免写失败 SSE、误报读取故障及触发渠道禁用。
- **限制**: 仍受重试次数限制；单次上游要求等待超过 30 秒则明确停止，不提前重试；已输出、渠道/Key 不可用或状态指纹变化不重放。不能解决客户端或中间代理本身的断线原因。
- **验证**: `go test ./... -count=1 -timeout 5m`、`go test -race ./router ./relay/controller ./relay/helper ./controller -run 'TestResponses|TestRetryStays' -count=1 -timeout 5m`、`go build ./...`、`go vet ./...`、`git diff --check` 通过；race 命令中的 relay/helper 无匹配测试，扫描器经完整路由调用覆盖。未调用真实 Azure 上游、未发布。
- **关联计划**: `docs/plans/2026-10-22-responses-prelude-retry.md`

### docs(responses): v0.1.43 修改总结与发布后复审
- **分支**: `main`
- **类型**: docs / review
- **涉及文件**: `docs/reviews/v0.1.43-responses-prelude-review.md`、`docs/CHANGELOG.md`
- **说明**: 复查 v0.1.42 至 v0.1.43 的修复、重试边界、状态记录、ping 和测试覆盖；记录发布结果、生产日志验收步骤及未验证范围。此次不改运行时代码。
- **验证**: 重新运行 `go test ./... -count=1 -json`（27 个测试包通过，1008 条测试及子测试通过，5 项真实上游测试跳过）、六包完整 race 测试、`go build ./...`、`go vet ./...`、发布差异检查，均通过。
- **关联计划**: `docs/plans/2026-10-22-responses-prelude-retry.md`

## 2026-10-22

### release: v0.1.43 发布 Responses 前置事件重试修复
- **分支**: `main`
- **类型**: release
- **涉及文件**: `VERSION`、`docs/CHANGELOG.md`、`docs/plans/2026-10-22-responses-prelude-retry.md`
- **说明**: 用户授权推送提交、创建 tag 并触发镜像构建。已 fetch 远端确认最新版本为 v0.1.42，发布 v0.1.43，包含修复提交 `1f72b55`；tag 触发现有工作流构建 amd64/arm64 镜像至 Docker Hub 与 GHCR。
- **验证**: 修复已通过全量测试、相关 race 测试、`go build ./...`、`go vet ./...`；本次仅更新发布版本与记录。
- **关联计划**: `docs/plans/2026-10-22-responses-prelude-retry.md`

### fix(responses): 缓冲前置事件以恢复 OpenAI / Azure 流内 429 重试
- **分支**: `main`
- **类型**: fix / test
- **涉及文件**: `relay/controller/opeai_response.go`、`relay/helper/stream_scanner.go`、`relay/util/relay_meta.go`、`controller/retry_policy.go`、`relay/controller/responses_error_test.go`、`relay/controller/responses_state_test.go`、`relay/controller/responses_compat_audit_test.go`、`router/responses_lifecycle_test.go`、`AGENT.md`
- **说明**: OpenAI 与 Azure 共用的 Responses 流处理器在首个非前置事件前缓冲 created/in_progress/queued（最多 32 个事件、1 MiB），同时推迟 ping。前置阶段遇到流内 429、EOF 或缓冲超限，未提交的事件被丢弃，沿用同 provider 与会话资源边界重试；开始输出后仍不重放，客户端取消明确停止重试。成功时先记录状态再按原顺序输出原始 JSON，失败尝试的前置响应 ID 不入缓存。
- **关联计划**: `docs/plans/2026-10-22-responses-prelude-retry.md`
- **验证**: `go test ./... -count=1`、`go test -race ./router ./relay/controller ./relay/helper ./controller -run 'TestResponses|TestRetryStays' -count=1`、`go build ./...`、`go vet ./...`、`git diff --check` 均通过。完整路由验证 OpenAI/Azure 前置事件后 429 切换备用渠道、完整正文重放、单次扣费及失败状态不泄漏；覆盖 ping、缓冲上下界、EOF、非法历史、provider/会话边界、取消和状态缓存失败。未执行真实上游/Codex 联调，未发布或部署。

### fix(responses): v0.1.42 增加临时 429 重试诊断
- **分支**: `main`
- **类型**: fix / test / release
- **涉及文件**: `controller/relay.go`、`controller/retry_policy.go`、`model/cache.go`、`relay/controller/opeai_response.go`、`relay/helper/common.go`、`router/responses_lifecycle_test.go`、`VERSION`、`AGENT.md`
- **说明**: INFO 日志以 `responses_retry_diag` 标记 HTTP/SSE 错误、首次写入来源、剩余重试次数、provider/状态渠道约束、候选过滤数量和最终停止原因。候选样本最多 20 个，不记录正文或密钥，不增加数据库查询，不改变重试及流转发行为。确认线上根因后移除这些临时日志。
- **关联计划**: `docs/plans/2026-10-22-responses-retry-diagnostics.md`
- **验证**: `go test ./... -count=1`、`go build ./...`、`go vet ./...`、`git diff --check` 均通过。

## 2026-10-16

### fix(ci): 保护当前镜像版本并恢复被误删的发布 tag
- **分支**: `main`
- **类型**: fix / ci
- **涉及文件**: `.github/workflows/docker-image-amd64.yml`、`.github/workflows/restore-image-tag.yml`、发布计划文档
- **说明**: v0.1.41 发布核验发现清理步骤依赖 API 排序，保留旧版本却删除了当前版本。改为版本倒序并强制保留当前 tag，支持从已有不可变 manifest 恢复 Docker Hub tag；应用发布提交与 Git tag 保持不变。

### release: v0.1.41 Responses 路由与重试诊断修复
- **分支**: `main`
- **类型**: release / fix / test
- **涉及文件**: `VERSION`、`service/channel_affinity.go`、`service/channel_affinity_invalidation_test.go`、`relay/helper/stream_scanner.go`、`router/responses_lifecycle_test.go`、`docs/releases/v0.1.41-responses-retry.md`
- **说明**: 发布复审补齐失效亲和的 key/重试标记清理，确保 ping 协程完成清理后才释放 WaitGroup；增加大正文在 429 后切换成功、完整重放及单次扣费回归。用户授权 GitHub tag 触发多架构镜像发布，线上更新后再执行真实大文本验收。
- **关联计划**: `docs/plans/2026-10-16-responses-retry-disabled-channel.md`

### fix(responses): 禁用渠道路由校验及重试停止诊断
- **分支**: `main`
- **类型**: fix / test
- **涉及文件**: `model/cache.go`、`middleware/distributor.go`、`controller/relay.go`、`controller/retry_policy.go`、`relay/util/retry_log.go`、`relay/helper/stream_scanner.go`、`controller/responses_disabled_cache_test.go`、`router/responses_lifecycle_test.go`
- **说明**: response ID 与亲和命中后读取数据库中的最新渠道状态；Responses 选渠失败不再复用旧渠道对象。保留聚合重试明细，追加停止原因并记录实际 key 索引；修复 ping 消费扫描完成信号导致日志延迟落库的问题，覆盖 HTTP/SSE 首事件 429 及禁用渠道回归。
- **关联计划**: `docs/plans/2026-10-16-responses-retry-disabled-channel.md`

## 2026-09-30

### release: v0.1.40 Responses 兼容修复
- **分支**: `main`
- **类型**: release / docs
- **涉及文件**: `VERSION`、`docs/releases/v0.1.40-responses-compat.md`、本次 Responses 修复及验收文档。
- **说明**: 远端最新版本 v0.1.39，用户授权发布下一补丁版本 v0.1.40；tag 推送触发现有单一工作流构建 amd64/arm64 镜像至 Docker Hub 和 GHCR。详细修改、验证证据和后续工作入口见发布文档。

### fix(responses): 补齐上游失败事件规范化与 ping 后错误验收
- **分支**: `main`
- **类型**: fix / test
- **涉及文件**: `controller/relay.go`、`relay/controller/responses_error.go`、`relay/controller/opeai_response.go`、Responses 回归测试、`router/responses_lifecycle_test.go`、验收文档、`AGENT.md`
- **说明**: 上游 `response.failed` 的数字错误码、空/null/缺失错误和空白字段先规范化再发送，保证单个终止事件，保留序号、响应元数据、大整数和扩展字段；合法事件保持原样。Responses 渠道错误处理在请求返回前完成，修复生命周期测试复现的后台配置读取竞态。
- **验证**: 最终源码隔离副本全量 `go test ./... -count=1`（27 包）、`go build ./...`、`go vet ./...` 及六包相关 race 通过。10 个 SSE 边界用例、五个完整路由场景通过；备用渠道存在时流开始后仍不重放，首个输出前 HTTP 429 保留原 Provider 重试。真实 Codex CLI 0.159.0 经本地生产路由调用官方无余额 key：正常读取 1.92s、先发 ping 2.42s，均直接报 `Quota exceeded`，每轮只调用上游一次，零扣费、无消费日志。未执行真实 Azure 密文联调或生产部署。
- **关联计划**: `docs/plans/2026-09-30-responses-failure-compat.md`
- **最终审查**: `docs/responses-compat-release-2026-09-30.md`

### fix(responses): 流中止改发规范的 response.failed 终止事件
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/controller/responses_error.go`、`relay/controller/opeai_response.go`、`relay/controller/responses_error_test.go`、`relay/controller/responses_state_test.go`
- **说明**: 此前流已开始输出后中止时写的是裸 `{"type":"error",...}`（或直接转发上游同形状的事件）。Codex 的 `process_responses_event` 对 `type == "error"` 只处理 flex 不可用，其余静默丢弃，于是客户端只看到流提前结束，报 `stream disconnected before completion: stream closed before response.completed` 并反复重试，真实错误（限流、上下文超限等）永远透不出来。现在统一补一个带嵌套 `response.error{code,type,message}` 的 `response.failed` 事件（含 `event:` 行，code 强制转字符串），上游已给出合规 `response.failed` 时不重复追加；状态缓存失败路径仍不透出 response id。
- **验证**: `go build ./...`、`go vet ./...`（`output/` 草稿目录的既有报错无关）、`go test ./relay/controller/ -run TestResponses` 全部通过；新增回归覆盖裸 error 事件、缺终止事件、上游合规 failed 三种中止路径。真实联调：用无余额的 OpenAI key 打 `gpt-5.1` 流式 `/v1/responses`，上游返回 200 且事件序列为 `response.created` → `response.in_progress` → `error(credit_balance_exhausted)` → `response.failed`；旧二进制在 `error` 事件就停掉 scanner，输出以 `event: error` 结束、无终止事件（Codex 侧即报 stream closed before response.completed），新二进制补出带嵌套 `response.error` 的 `response.failed`，内部状态 429、只写错误日志、不写消费日志、配额未扣。
- **Codex 实测**: 本地 Codex CLI 0.159.0（`wire_api=responses`）对同一 key、同一渠道对照：修复前依次报 `Reconnecting... 1/5`～`5/5`，最终 `stream disconnected before completion: stream closed before response.completed`，linkinfra 共收到 6 次请求、耗时 13s；修复后首轮即报 `Quota exceeded. Check your plan and billing details.`，只有 1 次请求、耗时 2s，不再重试。补充测试：状态缓存失败路径断言以 `response.failed` 收尾且不带 response id（该断言在修复前代码上失败）；`TestResponsesFailureEventCodeIsString` 固定非字符串 code 转字符串与空错误兜底。

## 2026-09-28

### fix(release): TypeSafe 全链路验收与 v0.1.39 发布
- **分支**: `release/typesafe-v0.1.39`
- **类型**: fix / test / ci
- **涉及文件**: `controller/relay.go`、`router/systemone_lifecycle_test.go`、两个 Docker 发布工作流、版本及发布文档。
- **说明**: 合并 origin/main 的 Messages 修复，补充从真实管理 API 创建渠道到客户端调用的完整验收；修复 System One 错误处理越过请求生命周期、仅由一个工作流发布多架构镜像。
- **验证**: 全量 test/build/vet 和相关五包 race 通过；真实 TypeSafe 全链路返回 278/20 tokens，6 quota，对账一致；前端生产构建通过。
- **关联计划**: `docs/plans/2026-09-28-typesafe-release.md`
- **发布记录**: `docs/releases/v0.1.39-typesafe.md`

## 2026-09-27

### feat(typesafe): 补齐独立渠道类型和默认地址
- **分支**: `main`
- **类型**: feat
- **涉及文件**: 渠道常量、provider、API 类型/适配器注册、类型与模型目录、上游模型发现、渠道测试、相关测试和接入文档；关联前端 `linkinfra-web` 渠道表单和类型常量。
- **说明**: 新增 TypeSafe 类型 50，默认地址 `https://api.typesafe.ai`，登记三个 Jev 模型。后台自动填入默认配置，原生模型发现解析 `models[].name`，已有自定义渠道继续兼容。
- **验证**: 后端全量 `go test ./...`、完整 build/vet 通过；前端 TypeScript 检查和隔离最终源码 Next.js 生产构建通过。
- **关联计划**: `docs/plans/2026-09-27-typesafe-channel.md`

### fix(typesafe): 清理重试鉴权头并恢复退款令牌状态
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `middleware/distributor*.go`、`model/relay-quota*.go`、`model/token.go`、`controller/channel-test-systemone.go`、`controller/channel_systemone_test.go`、`relay/controller/systemone*.go`、`router/systemone_test.go`。
- **说明**: 推送前复审修复上一渠道鉴权头残留、退款后令牌仍标为耗尽及旧鉴权快照覆盖退款状态。后台测试复用答案校验，异常 3xx 返回 502。
- **验证**: 最终源码全量 `go test ./...`、五个相关包针对性 race、完整 build/vet 全部通过；详见 `docs/typesafe-review-2026-09-27.md`。
- **关联计划**: `docs/plans/2026-09-27-typesafe-review.md`

### fix(typesafe): 修复事务计费、响应校验及错误重试边界
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `model/audio-quota.go`、`model/relay-quota*.go`、`relay/controller/systemone*.go`、`controller/relay.go`、`controller/channel-test-systemone.go`、相关测试与接入文档。
- **说明**: 故障注入复现并修复部分预扣、结算失败仍返回成功、请求期间价格漂移、不完整答案和空错误消息；计费使用即时事务与十进制价格快照，零用量也写日志。保留 Retry-After，修复亲和跳过重试返回空 200，并避免 TypeSafe 错误触发 xAI 特殊扣费。
- **关联计划**: `docs/plans/2026-09-27-typesafe-review.md`
- **验证**: 六个相关包回归、额度与 System One 针对性 race、隔离源码完整 build/vet 通过。故障复现、修复及生产验证边界见 `docs/typesafe-review-2026-09-27.md`。

### feat(typesafe): 接入 System One 原生请求、计费和日志
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `router/relay-router.go`、`router/systemone_test.go`、`relay/constant/relay_mode.go`、`relay/controller/systemone*.go`、`controller/relay.go`、`controller/channel-test.go`、`controller/channel-test-systemone.go`、`controller/channel_systemone_test.go`、`common/model-ratio.go`、`docs/typesafe-systemone.md`。
- **说明**: 新增 `/v1/systemone`，使用自定义渠道配置 TypeSafe，保留原生结构化请求和响应，复用鉴权、路由、重试、来源监控及结算日志。默认 Jev 输入价格 $0.042/百万 tokens，输出免费；实际 usage 结算，失败退款，后台渠道测试使用原生协议。
- **验证**: 上游密钥最小实测 HTTP 200；common、relay/controller、router、controller、middleware 相关包回归通过，覆盖失败退款、令牌限额、529 重试单次结算和 422 错误日志；隔离源码目录完整 build/vet 通过。
- **关联计划**: `docs/plans/2026-09-27-typesafe-systemone.md`
- **上线说明**: `docs/typesafe-systemone.md`；无 schema 迁移，需部署后端并配置启用渠道。
## 2026-09-23

### fix(messages): 统一检查渠道并修复 SDK 基址与查询参数
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/zhipu/adaptor.go`、`relay/channel/ali/adaptor.go`、`relay/channel/anthropic/adaptor.go`、`relay/helper/messages_audit_test.go`、`AGENT.md`
- **说明**: GLM、阿里 Messages 基址去除重复协议前缀并保留查询参数；GLM 增加备用密钥回退；Anthropic 规范化末尾斜杠和 /v1，原生 Messages 保留查询而 OpenAI 转换仍发 Messages。DeepSeek、千帆、MiMo 和已修复的 Moonshot/MiniMax/xAI 无需额外修改，AWS/Vertex 独立链路复核通过。
- **验证**: 9 个 HTTP 渠道 124 组实际分派测试及 Anthropic OpenAI 转换回归通过，全量 test/build/vet 通过。没有逐供应商在线调用，不据此宣称全部模型功能兼容。
- **关联计划**: `docs/plans/2026-09-23-messages-channel-audit.md`

### fix(minimax): 修复 Claude 请求绕过外层适配器
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/minimax/adaptor.go`、`relay/channel/minimax/adaptor_test.go`、`AGENT.md`
- **说明**: 与 Moonshot 相同，MiniMax 内嵌 OpenAI.DoRequest 导致真实发送绕过 Anthropic 路径和请求头。显式实现外层 DoRequest，规范化 root、/v1、/anthropic 基址、保留查询参数并添加渠道密钥回退。未修改消息体、公共转发逻辑或独立视频适配器。
- **验证**: 新增真实 HTTP 请求回归测试在修复前复现错误路径、错误凭据及协议头缺失，修复后通过；覆盖流式/非流式分派及三种协议路径。全量 go test ./...、go build ./...、go vet ./... 通过。未执行 MiniMax 官方接口在线调用。

### fix(xai): 兼容 Claude Code 无必填参数工具的 Schema
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/xai/adaptor.go`、`relay/channel/xai/adaptor_test.go`、`AGENT.md`
- **说明**: xAI Messages 实测将工具根 input_schema.required 缺失/null 均拒绝为 Schema 校验 400。仅在该渠道 Claude 协议补空数组，保留有效约束、嵌套 Schema、工具元数据和未知字段，不影响 OpenAI Chat/Responses 或其他渠道。
- **验证**: 最小请求缺失/null 各复现 400，补 [] 返回 200；完整 Claude Code 默认工具定义请求返回 200；真实 Claude Code 默认工具集 OK 请求、Read 工具调用和结果回传均成功。全量 test/build/vet 通过。之前关闭工具的验证未覆盖此故障，已补充验收规范。
- **关联计划**: `docs/plans/2026-09-23-kimi-grok-claude-fix.md`

### fix(relay): 修复 Kimi Claude 路径与 Grok system 角色兼容
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/moonshot/adaptor.go`、`relay/channel/moonshot/adaptor_test.go`、`relay/channel/xai/adaptor.go`、`relay/channel/xai/adaptor_test.go`、`AGENT.md`
- **说明**: Moonshot DoRequest 显式使用外层适配器，避免实际请求绕过 Anthropic 路径及请求头，并规范化基址、保留查询参数。xAI Claude 请求将消息列表中的 system 合并到顶层 system，修复新版 Claude Code 的 Invalid message role；其他协议及无 system 消息请求保持不变。中途系统指令提升后作用于完整推理，这是上游协议限制下的语义差异。
- **验证**: 全量 `go test ./...`、`go build ./...`、`go vet ./...` 通过。CC Switch 网关复现 404/400；官方直连修正请求均返回 200；实际 Claude Code 经本地修复适配器调用 kimi-k3 和 grok-4.7 均退出 0 并返回 OK。未部署线上。
- **关联计划**: `docs/plans/2026-09-23-kimi-grok-claude-fix.md`

## 2026-09-22

### feat(metrics): 重写按来源统计的多实例模型监控
- **分支**: `main`
- **类型**: feat / fix / perf
- **涉及文件**: `model/metrics_v2*.go`、日志/清理/选项、`controller/metrics_v2*.go`、模型目录/监控/relay、文本协议采集入口、配置/启动/路由、PG迁移与验证脚本；关联前端来源身份、列表/详情/图表、代理及测试。
- **说明**: 按每次上游尝试冻结来源和结果，随现有日志持久化；单数据库租约、分页断点与事务发布、持久化直方图、5m/小时/日汇总、来源快照和有界缓存替代页面扫日志。增加暂停/清理水位保护、状态/重建接口和独立PG索引迁移。V2默认关闭，未迁移生产数据库。
- **验证**: 六个相关Go包回归、采集/聚合race、完整build/vet、前端build/11项目录测试通过；隔离PG引擎百万行generic plan与低占比部分索引验证通过；浏览器来源与周期切换、空值、390px布局检查通过。真实多连接PG并发压测仍需在上线环境完成。
- **关联计划**: `docs/plans/2026-09-22-source-metrics-v2.md`
- **上线说明**: `docs/source-metrics-v2.md`

### docs(metrics): 规划 PostgreSQL 多实例来源监控 V2
- **分支**: `main`
- **类型**: docs
- **涉及文件**: `docs/plans/2026-09-22-source-metrics-v2.md`、`docs/CHANGELOG.md`
- **说明**: 基于现有监控和 rankings 代码审查，规划来源快照、上游尝试统计口径、单租约有界聚合、持久化直方图、版本化缓存、PG 索引、连接预算、清理保护及渐进上线。按用户提供的 PG、自动扩容、1～30 天查询要求设计；统计口径待确认，未修改运行代码或执行数据库迁移。
- **关联计划**: `docs/plans/2026-09-22-source-metrics-v2.md`

### fix(model-plaza): 按配置 provider 或渠道类型合并模型来源
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/model-provider.go`、`controller/model_plaza.go`、`controller/qianfan_test.go`
- **说明**: 来源优先采用 config.provider，未配置时使用渠道类型；忽略 provider 大小写和首尾空格，同一来源同名模型只展示一条。AWS、Vertex AI、OpenRouter 等独立展示，未知类型按编号区分。按用户明确要求取消最低价选择，固定使用该来源最小启用渠道 ID 的价格；实际路由、状态兼容组与计费不变。
- **验证**: controller/common 全包测试通过，覆盖已知类型来源唯一性、配置覆盖、跨类型同 provider 合并、空值回退、不同来源独立、非最低价稳定选择、筛选、分页与详情价格一致；隔离目录完整 build/vet 通过。
- **关联计划**: `docs/plans/2026-09-22-model-plaza-sources.md`

### fix(model-plaza): 区分 Azure 与 OpenAI 模型来源
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/model-provider.go`、`controller/qianfan_test.go`
- **说明**: Azure 渠道的公开来源独立标为 Azure，不再归入 OpenAI。继续按来源和模型名合并同来源的多个渠道；模型卡片、筛选与详情沿用接口返回的来源标识。
- **验证**: OpenAI/Azure 和 Baidu/DeepSeek 各三个渠道时分别只返回两条模型记录，来源标识、计数、筛选、分页与详情价格一致；controller/common 测试及隔离目录完整 build/vet 通过。

### fix(model-plaza): 合并同一厂商下重复的模型价格条目
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/model_plaza.go`、`controller/model_metrics.go`、`controller/qianfan_test.go`
- **说明**: 模型广场在统计与分页前按厂商和模型名去重，同组选择折扣后最低价渠道，同价按渠道 ID 稳定选择；不同厂商分类独立保留。无渠道参数的详情复用去重规则，已有渠道详情链接保持兼容，实际调用路由与计费不变。
- **验证**: 三渠道同模型、折扣与同价选择、厂商计数、分页、详情兼容回归及 controller 全包测试通过；隔离检出目录完整 `go build ./...`、`go vet ./...` 通过。

## 2026-09-21

### perf(rankings): 发布前审查与 PostgreSQL 覆盖索引
- **分支**: `main`
- **类型**: perf / fix
- **涉及文件**: `model/ranking_index.go`、`model/ranking_aggregator.go`、`model/ranking_cache.go`、`model/log.go`、`model/main.go`、排名性能测试、Anthropic/AWS Claude 适配器与测试、PG 迁移和发布说明。
- **说明**: 日统计新增 PG 部分覆盖索引并兼容通用预编译计划；空闲调度零写入、未变化快照不传输 JSON、日志清理分批且关闭榜单仍保护水位，修复 AWS Claude 缓存用量遗漏。
- **关联计划**: `docs/plans/2026-09-21-rankings-review.md`
- **验证记录**: `docs/releases/v0.1.34-rankings-review.md`

### feat(rankings): 每日模型用量趋势与排行榜
- **分支**: `main`
- **类型**: feat / perf
- **涉及文件**: `model/ranking*.go`、`model/log.go`、`model/option.go`、`model/main.go`、`controller/ranking*.go`、`relay/controller/` 文本结算路径、`relay/channel/anthropic/`、`relay/model/misc.go`、`router/api-router.go`、`main.go`、`common/config/config.go`、迁移脚本与说明。
- **说明**: 按完整 UTC 日汇总文本模型 Token，保留实际 provider 快照，发布趋势与日/周/月榜；公开接口只读内存快照。加入租约隔离、幂等覆盖、次日复核、失败发布重试及日志清理保护，归一化 Claude 缓存用量而不更改计费公式。
- **关联计划**: `docs/plans/2026-09-21-model-rankings.md`
- **验证**: 隔离检出目录中完整 Go build/vet、model/controller/文本结算/Anthropic 回归测试通过；前端生产构建与桌面、390px、320px 浏览器检查通过，周期切换不新增请求。
- **发布说明**: `docs/model-rankings.md`。未部署，未对现有数据库执行迁移。

### docs(release): 整理 v0.1.32 Provider 与状态绑定复用说明
- **分支**: `main`
- **类型**: docs
- **涉及文件**: `docs/releases/v0.1.32-provider-state-binding.md`、`docs/CHANGELOG.md`
- **说明**: 汇总前后端实现、路由规则、缓存与升级限制、代码入口及验证结果，随 v0.1.32 tag 发布供复用。

### fix(responses): 补齐代码审查发现的引用与错误响应边界
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `service/responses_state.go`、`service/responses_state_test.go`、`relay/controller/opeai_response.go`、`relay/controller/responses_state_test.go`、`docs/channel-provider.md`、`AGENT.md`
- **说明**: 没有密文的 reasoning/compaction ID 固定原渠道和密钥，未知 ID 不允许仅凭 Provider 头恢复；流式首事件前失败时清除 SSE 响应头以正确返回 JSON 错误。
- **验证**: 相关六个包回归测试、service race 检查、完整 build/vet 通过；新增首事件前后缓存故障和无密文 ID 回归测试。
- **关联计划**: `docs/plans/2026-09-21-responses-state-binding.md`

### feat(responses): 按 thinking 和压缩历史绑定原 Provider
- **分支**: `main`
- **类型**: feat / fix
- **涉及文件**: `service/responses_state*.go`、`model/channel_provider.go`、`middleware/distributor.go`、`controller/relay.go`、`controller/retry_policy.go`、`relay/controller/opeai_response.go`、`relay/controller/responses_request.go`、`relay/channel/openai/adaptor.go` 及回归测试；前端渠道 Provider 说明。
- **说明**: 根据用户追加要求，记录实际返回状态的指纹和来源，带 reasoning/compaction 的后续请求首次选渠也固定原 Provider；服务端引用固定渠道/key，未知或冲突来源明确失败。普通明文请求保留原首次路由；不清理历史正文。Redis 存储来源索引，未启用 Redis 时用有界本地缓存；支持普通、SSE 和 compact，模型映射保留未知字段与 false/0，修复 Azure compact 路径，防止流已开始后重放及本地缓存故障自动禁用上游。
- **验证**: service/model/controller/middleware/Responses/OpenAI 适配器测试、service 的 race 检查及 `go build ./...`、`go vet ./...`、前端 TypeScript 检查通过；模拟流式与非流式上游和下一轮实际分发，覆盖高优先级跨 provider 候选排除、状态原样保留及用户隔离。未部署，未执行真实 OpenAI/Azure 调用。
- **关联计划**: `docs/plans/2026-09-21-responses-state-binding.md`

### feat(channel): 支持按 Provider 限制失败重试
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `model/channel.go`、`model/channel_provider.go`、`model/cache.go`、`middleware/distributor.go`、`controller/retry_policy.go`、`controller/relay.go` 及相关测试；前端 `linkinfra-web/sections/channel/channel-form.tsx`。
- **说明**: 渠道 config 新增 provider，前端支持新建与编辑。首次选渠后固定本次请求的 provider，重试只选择同 provider 渠道，保留模型/用户组权限、优先级和权重；耗尽后停止，不进入循环或最后渠道兜底。留空保留原行为，不增加会话绑定，不改写 thinking/compaction，不涉及数据库迁移。
- **验证**: 后端 model/controller/middleware 回归及 `go build ./...`、`go vet ./...` 通过；前端 TypeScript 检查通过。未部署、未修改线上渠道配置，未执行真实上游调用。
- **关联计划**: `docs/plans/2026-09-21-channel-provider-retry.md`

## 2026-09-21

### fix(xai): 完善 Chat、Messages、Responses 自动路径与渠道鉴权
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/xai/adaptor.go`、`relay/channel/xai/adaptor_test.go`、`docs/CHANGELOG.md`
- **说明**: 核实 xAI 已按客户端协议分流至 `/v1/chat/completions`、`/v1/messages`、`/v1/responses`，Messages/Responses 由原生 controller 处理。补齐根地址和 `/v1` 地址的兼容，避免重复版本前缀，保留查询参数和子路径；鉴权优先使用本次选中的渠道密钥，空值回退 APIKey，保留 Anthropic version/beta 头。
- **验证**: xAI/MiniMax/relay controller/controller 回归通过；隔离代码副本 `go build ./...`、`go vet ./...` 通过（SQLite C 依赖有既有警告）。使用用户提供的测试凭据，经修改后的 xAI adaptor 调用 `grok-4.20-0309-non-reasoning`，三种协议各自流式/非流式共 6 项均 HTTP 200，检查回复、非流式 usage 和流结束事件；凭据未写入文件。未部署或修改渠道配置。
- **官方接口依据**: https://docs.x.ai/openapi.json

## 2026-09-18

### fix(gemini): 补齐模型发现接口及平台上游回退
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/channel.go`、`controller/channel_upstream_update.go`、`controller/model.go`、`router/relay-router.go`、`controller/gemini_models_test.go`、`router/gemini_models_test.go`
- **说明**: 参考本地 new-api，新增 `/v1beta/openai/models` 和 `/v1beta/models`，复用现有模型目录与 TokenAuth。Gemini 上游模型发现仅在兼容入口返回 404 时回退 `/v1/models`，新建、已有渠道及自动同步共用逻辑。
- **验证**: Gemini 回归测试通过，覆盖模型列表格式、三种鉴权方式、未认证/无效令牌、路径前缀、404 回退与失败传播、非 404 不回退、三个获取入口；`go build ./...`、`go vet ./...` 通过。未执行真实上游或线上部署验证。
- **关联计划**: `docs/plans/2026-09-18-gemini-model-list.md`

### fix(model-plaza): 按渠道独立展示同名模型
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/model-provider.go`、`controller/model_plaza.go`、`controller/model_metrics.go`、`controller/qianfan_test.go`；关联前端 `linkinfra-web` 的目录类型、首页目录工具及组件、模型广场、详情路由与组件、目录测试。
- **说明**: 根据用户要求，以渠道 ID 和模型名共同标识条目，不再跨渠道合并同名模型或取最优折扣；千帆条目保留 Baidu 分类，各渠道分别计数、计算折扣和展示详情价格。前端同步修正二次去重、列表标识、详情链接和 All 总数。监控保持模型汇总并标注范围；无渠道参数且存在多个来源的旧详情链接不再任意选择价格。
- **验证**: 后端 common/controller 回归通过，覆盖独立价格、厂商计数、跨页顺序、重复配置、禁用渠道及详情参数；隔离工作树完整 `go build ./...`、`go vet ./...` 通过。前端类型检查及 10 项目录测试通过。未部署线上，未修改实际渠道配置。
- **关联计划**: `docs/plans/2026-09-18-model-plaza-per-channel.md`

### fix(model-plaza): 修正千帆第三方模型的厂商分类
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/model-provider.go`、`controller/qianfan_test.go`、`docs/CHANGELOG.md`
- **说明**: 将千帆 V2 纳入聚合渠道，按模型名前缀识别 DeepSeek、GLM 等真实厂商，补齐 Qwen3、Kimi 前缀。修复第三方模型被归为 Baidu、与官方渠道同名合并后分类随渠道顺序变化的问题；未知模型仍回退 Baidu，同名去重与最优折扣保持不变。
- **验证**: 新增回归先复现旧逻辑失败，修复后 `go test ./common ./controller -count=1` 通过，覆盖厂商筛选、计数、渠道顺序、去重、禁用渠道及折扣。隔离工作树 `go build ./...`、`go vet ./...` 通过；未部署线上，未修改渠道配置。

### feat(ali): 同步百炼模型目录并保留思考与工具参数
- **分支**: `main`
- **类型**: feat / fix
- **涉及文件**: `relay/channel/ali/adaptor.go`、`relay/channel/ali/constants.go`、`relay/channel/ali/request_test.go`、`relay/channel/ali/live_test.go`、`docs/ali-model-api-sync-2026-09-18.md`
- **说明**: Ali Chat/Embedding 改为原始 JSON 局部改写模型名，保留思考、并行工具、工具参数流式输出及显式 false/0，保留阿里原生 token 限制语义。Responses 迁移至 `/compatible-mode/v1/responses`，鉴权优先使用本次选中的渠道密钥，并更新 Qwen 3.8/3.7、Coder/VL/Omni 与文本向量目录。Messages 延续原生透传并验证 `output_config` 的推理力度与 JSON Schema。
- **验证**: 用户指定北京业务空间的 4 个文本/代码模型、3 个向量模型、两轮思考、并行工具、复杂参数流式输出、Messages Schema/effort 及 Responses 新路径通过上游实测；最终 15 个子用例经首次执行与定向补测全部通过。隔离工作树完整 `go build ./...`、`go vet ./...` 及 Ali/util 回归通过；未部署，凭据未写入仓库。
- **关联计划**: `docs/plans/2026-09-18-ali-model-api-update.md`

### feat(pricing): 模型折扣配置、计费及公开价格展示
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `common/model-discount.go`、`model/model-discount.go`、`model/option.go`、`controller/pricing.go`、`controller/option.go`、`controller/model_plaza.go`、`controller/model_metrics.go`、`relay/util/ratio.go`、`relay/util/relay_meta.go`、`relay/controller/` 中的文字、图片、音频及视频计费入口、Flux 和豆包适配器；关联前端 `linkinfra-web` 的价格配置及模型广场。
- **说明**: 新增模型折扣，默认 1.0，合法范围为大于 0 且不超过 1。单个与批量配置使用现有 Option 持久化，基础价格不变；现有计费金额额外乘以模型折扣。公开价格卡片、表格和详情展示原价删除线、折后价及 OFF 比例。
- **验证**: 隔离代码副本 `go build ./...`、`go vet ./...`、`go test ./...` 全部通过；前端类型检查、生产构建及 9 项目录测试通过。本地浏览器使用模拟目录验证桌面卡片、表格、详情和 390px 手机布局，无脚本错误或手机横向溢出；未部署线上。
- **关联计划**: `docs/plans/2026-09-18-model-discount.md`

## 2026-09-16

### feat(qianfanv2): 百度千帆支持 Chat、Responses 与 Anthropic Messages
- **分支**: `main`
- **类型**: feat / fix
- **涉及文件**: `common/constants.go`、`controller/channel.go`、`controller/model.go`、`controller/qianfan_test.go`、`relay/channel/baidu/adaptor.go`、`relay/channel/baidu/constants.go`、`relay/channel/baidu/adaptor_test.go`、`relay/channel/baidu/request_test.go`、`relay/channel/baidu/live_test.go`；关联前端 `linkinfra-web/constants/index.ts`、`linkinfra-web/sections/channel/channel-form.tsx`
- **说明**: 保留渠道编号 15，更名为 `qianfanv2`，改用千帆 V2 API Key。按客户端协议转发到 `/v2/chat/completions`、`/v2/responses` 或 `/anthropic/v1/messages`，同步模型发现、默认模型和前端配置提示；保留扩展参数并兼容后台无 HTTP Body 的渠道测试。
- **验证**: 三种协议的流式和非流式上游请求均返回 200；Responses 使用 `deepseek-v3.2`。相关 Go 回归、隔离代码副本的完整 build/vet 通过。前端 ESLint 诊断与 HEAD 一致（表单原有 8 个错误）；真实模型发现遇到上游 429。
- **关联计划**: `docs/plans/2026-09-16-qianfanv2.md`

### feat(audio): 发布模型级分钟价格更新并补齐实际前端
- **分支**: `main`
- **类型**: feat / fix / docs
- **涉及文件**: `model/audio-pricing.go`、`model/option.go`、`controller/pricing.go`、`controller/audio-pricing_test.go`、`docs/gpt-transcribe-billing.md`
- **说明**: 单个/批量 pricing 接口支持设置或移除美元/分钟单价，在进程锁内合并所选模型；先校验并持久化，失败不修改运行价格。修正实际前端仓库与保存方式说明，前端另行提交管理界面、公开价格和消费日志。
- **验证**: 音频配置与目录、并发保存、余额、转录与流式回归通过；在不含本地 output 草稿的隔离检出目录执行 `go build ./...` 与 `go vet ./...` 通过。前端生产构建通过；本次未完成管理页浏览器点击或真实上游验收。
- **关联计划**: `docs/plans/2026-09-16-audio-pricing-completion.md`

## 2026-09-09

### feat(deepseek): 单渠道自动分发 Chat、Responses 和 Anthropic 协议（v0.1.19）
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `relay/channel/openai/adaptor.go`、`relay/channel/openai/deepseek.go`、`relay/channel/openai/deepseek_test.go`
- **说明**: DeepSeek 渠道继续复用 OpenAI adaptor，按请求协议自动选择 `/v1/chat/completions`、`/v1/responses` 或 `/anthropic/v1/messages`；统一使用渠道 key，Anthropic 分支补齐 version 默认值并透传 beta。只需配置一次 DeepSeek 渠道和 `https://api.deepseek.com`，也兼容 BaseURL 末尾的 `/v1`、`/anthropic`、`/anthropic/v1` 和斜杠。保留请求路径及查询参数，以及原有 Chat 请求体处理行为。
- **验证**: 三个官方上游端点均用测试 key 实测返回 200；本地回归覆盖生产 adaptor 工厂及实际 HTTP 发送链路、流式/非流式透传、地址规范化和鉴权头；`go test ./relay/channel/openai ./relay/channel/minimax ./relay/helper ./relay/controller`、`go build ./...`、`go vet ./...` 通过。测试 key 未写入仓库。

### fix(playground): 模型下拉读取后台实际可用模型（v0.1.18）
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `model/ability.go`、`controller/available_models.go`、`controller/available_models_test.go`、`router/api-router.go`；关联前端 `linkinfra-web/app/api/playground/models/route.ts`、`linkinfra-web/sections/playground/playground-page.tsx`
- **说明**: 新增登录用户模型列表接口，按用户分组和启用渠道筛选、去重并排序。Playground 使用该接口并禁用缓存，避免显示内置目录中后台未配置的模型；渠道管理原有目录保持兼容，用户提示使用英文。
- **关联计划**: `docs/plans/2026-09-09-playground-available-models.md`

### test(auth): 验证注册邮箱在用户管理列表中返回
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/register_test.go`；关联前端 `sections/user/tables/columns.tsx`、`sections/user/tables/index.tsx`、`sections/user/views/listing-page.tsx`
- **说明**: 回归测试覆盖邮箱注册后分页列表及按邮箱搜索返回正确邮箱。旧版关闭验证时未保存的邮箱无法自动恢复；前端空邮箱改为英文 No email linked，并禁用用户列表缓存。v0.1.17 已修复新注册的邮箱保存逻辑。

### fix(auth): 密码注册强制邮箱验证（v0.1.17）
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/config/config.go`、`common/verification.go`、`common/verification_consume_test.go`、`controller/user.go`、`controller/misc.go`、`controller/option.go`、`controller/option_test.go`、`controller/register_test.go`、`model/user.go`、`model/option.go`、`model/option_email_verification_test.go`
- **说明**: 密码注册必须提供合法邮箱和有效验证码，旧配置不能关闭验证；验证码原子消费并限制错误尝试，注册与邮箱绑定重新检查邮箱占用，发码与注册共用邮箱白名单规则。相关用户提示和验证码邮件统一使用英文。
- **验证**: `go test ./common ./controller ./model`、`go build ./...`、`go vet ./...` 通过；英文文案调整后已重跑 controller 测试、编译和静态检查。
- **上线要求**: 配置可用的 Resend API key 和发件地址；邮件服务不可用时无法完成密码注册。
- **关联计划**: `docs/plans/2026-09-09-registration-email-verification.md`

## 2026-09-03

### feat(email): 邮件发送迁移到 Resend，移除 SMTP
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `common/config/config.go`、`model/option.go`、`controller/option.go`、`common/message/email.go`、`common/message/email_test.go`（新增）、`controller/notification.go`、`router/api-router.go`
- **说明**: `SendEmail` 改为直接调用 Resend HTTP API（`POST /emails`，`net/http` 实现，不引入 SDK），签名不变，7 处业务调用点无需修改；系统设置删除 `SMTP*` 五项，新增 `ResendApiKey`（`GetOptions` 脱敏规则增加 `ApiKey` 后缀，不回显）与 `ResendFrom`；测试接口 `/api/test/smtp` 改为 `/api/test/email`。前端 `linkinfra-web` 同步把设置页 SMTP 卡片替换为 Resend 卡片并重命名测试路由。单测覆盖成功、未配置、Resend 返回 4xx、空收件人四种情况。
- **关联计划**: `docs/plans/2026-09-03-resend-email.md`

### fix(email): 代码审查修复：from 显示名处理、错误脱敏、开启邮箱验证前置校验
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/message/email.go`、`common/message/email_test.go`、`controller/misc.go`、`controller/option.go`、`controller/option_test.go`（新增）
- **说明**: `ResendFrom` 已含显示名（如 `Support <x@y.com>`）时原样使用，避免拼成非法 from 导致全站发信失败；系统名称含 RFC 5322 特殊字符时加引号转义。验证码与重置密码接口不再把 Resend 原始错误返回给匿名用户，改为通用文案并记 `SysError`。`validateOptionUpdate` 新增：未配置 Resend 时禁止开启 `EmailVerificationEnabled`。新增 7 个单测。
- **关联计划**: `docs/plans/2026-09-03-resend-email.md`

## 2026-08-25

### fix(channel): 渠道类型接口返回 Qwen 与 ZAI 新名称
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/model.go`
- **说明**: 独立前端的渠道类型下拉框数据来自后端 `/api/channel/types`，此前仅修改前端备用常量不会影响实际界面。现将类型 17、16 的后端展示名分别由“阿里通义千问”“智谱 ChatGLM”改为“Qwen”“ZAI”。

### chore(web): 删除后端仓库内置旧前端
- **分支**: `main`
- **类型**: chore
- **涉及文件**: `web/air`、`web/berry`、`web/default`、`web/build.sh`、`web/README.md`、`web/THEMES`（删除），`Dockerfile`
- **说明**: 独立前端已迁移至 `linkinfra-web`，删除后端仓库内三套旧 React 前端和构建脚本；保留 `web/build/.gitkeep` 以满足 Go `embed` 编译匹配，Dockerfile 改为纯 Go 构建，不再安装 Node 或复制旧前端产物。

## 2026-08-24

### feat(xai): 支持 OpenAI Chat、Responses 与 Claude Messages 三协议
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `relay/channel/xai/adaptor.go`、`relay/channel/xai/adaptor_test.go`（新增）
- **说明**: xAI adaptor 支持 `/v1/chat/completions`、`/v1/responses`、`/v1/messages`；保留 Responses 资源查询/删除路径和查询参数，Claude 分支补齐 `anthropic-version` 默认值与 `anthropic-beta` 透传，Claude/Responses 保持原生请求透传，并统一裁剪 BaseURL 尾部斜杠。三条 xAI 官方端点均已实测成功；全量单测及 `go vet` 通过。

### chore(web): 智谱渠道显示名称改为 ZAI
- **分支**: `main`
- **类型**: chore
- **涉及文件**: `web/default/src/constants/channel.constants.js`、`web/air/src/constants/channel.constants.js`、`web/berry/src/constants/ChannelConstants.js`
- **说明**: 三套前端主题中的渠道类型 16 展示名称由“智谱 ChatGLM”统一调整为“ZAI”。

## 2026-08-21

### feat(minimax): minimax adaptor 改嵌入 openai 支持 chat/response/Claude 3 路径
- **分支**: `feat/zhipu-claude-dispatch`
- **类型**: feat
- **涉及文件**: `relay/channel/minimax/adaptor.go`、`relay/channel/minimax/adaptor_test.go`（新建）、`common/constants.go`
- **说明**: minimax adaptor 嵌入 `openai.Adaptor` 复用 OpenAI 兼容链路（chat `/v1/chat/completions` + responses `/v1/responses`），废弃旧 `/v1/text/chatcompletion_v2` 路径；override `GetRequestURL`/`SetupRequestHeader` 加 Claude 分支（base 填 `api.minimaxi.com` 拼 `/anthropic/v1/messages` + `Bearer` + `anthropic-version`/`beta`）。Claude/Responses 走原生 passthrough（不经 `ConvertRequest`，响应由 controller 层处理），chat 复用 openai `DoResponse`。默认 base 改 `api.minimaxi.com`（国际站，chat/response/anthropic 同域不同路径）。补 2 单测。`go build/vet/test` 通过。
- **关联计划**: `docs/plans/2026-08-20-zhipu-claude-protocol-dispatch.md`

### feat(moonshot): 新建 moonshot adaptor 支持 Claude 协议
- **分支**: `feat/zhipu-claude-dispatch`
- **类型**: feat
- **涉及文件**: `relay/channel/moonshot/adaptor.go`（新建）、`relay/channel/moonshot/adaptor_test.go`（新建）、`relay/constant/api_type.go`、`relay/helper/main.go`、`relay/channel/openai/compatible.go`
- **说明**: moonshot（Kimi）原走 openai adaptor、无独立 adaptor。新建 moonshot adaptor 嵌入 `openai.Adaptor`（复用 OpenAI 链路 ConvertRequest/DoResponse），override `GetRequestURL`/`SetupRequestHeader` 加 Claude 分支：Claude 原生请求走 moonshot anthropic 兼容端点 `base + /anthropic/v1/messages`（base 填 `api.moonshot.cn`，同 base 兼顾 OpenAI `/v1/chat/completions`）+ `Bearer` + `anthropic-version`/`beta`。注册 `APITypeMoonshot` + `ChannelType2APIType`/`GetAdaptor`。break `openai↔moonshot` import cycle：`compatible.go` 内联 moonshot `ModelList` 移除 moonshot import。`go build/vet/test` 通过；实测 `api.moonshot.cn/anthropic/v1/messages` 返回标准 Anthropic，model `moonshot-v1-8k`。
- **关联计划**: `docs/plans/2026-08-20-zhipu-claude-protocol-dispatch.md`

### fix(zhipu): Claude 分支补 anthropic-version/beta 头 + BaseURL 裁斜杠，补单测
- **分支**: `feat/zhipu-claude-dispatch`
- **类型**: fix
- **涉及文件**: `relay/channel/zhipu/adaptor.go`、`relay/channel/zhipu/adaptor_test.go`（新增）
- **说明**: code review 发现智谱 Claude 分支只设了 `Authorization`，遗漏 `anthropic-version`（智谱 anthropic 端点需用它识别 Claude 格式请求体）和 `anthropic-beta` 透传。参照 `ali` adaptor 补齐；`GetRequestURL` 用 `strings.TrimRight` 裁 BaseURL 尾部斜杠。补 3 个单元测试覆盖 Claude/OpenAI 分支（URL 拼接、`Bearer` + `anthropic-version` 默认 + `anthropic-beta` 透传）。`go build ./... && go vet && go test` 通过。
- **关联计划**: `docs/plans/2026-08-20-zhipu-claude-protocol-dispatch.md`

## 2026-08-20

### feat(zhipu): 智谱渠道支持 Claude 协议自动分发
- **分支**: `feat/zhipu-claude-dispatch`
- **类型**: feat
- **涉及文件**: `relay/channel/zhipu/adaptor.go`、`docs/plans/2026-08-20-zhipu-claude-protocol-dispatch.md`（新增）
- **说明**: 智谱 adaptor 原仅支持 OpenAI 协议（v3/v4 + JWT），接 Claude Code 只能用绕法（选 claude 渠道类型 + 填智谱 anthropic 路径），导致智谱 GLM 消耗被记到 claude 渠道类型，未来"渠道类型消耗排行"会失真。现 `GetRequestURL` / `SetupRequestHeader` 加 `meta.Mode == constant.RelayModeClaude` 分支：Claude 原生请求（`/v1/messages`，由 `Path2RelayMode` 映射为 `RelayModeClaude`）走智谱 anthropic 兼容端点 `/api/anthropic/v1/messages` + `Authorization: Bearer <渠道key>`（`meta.ActualAPIKey`），消耗归属智谱渠道 `ChannelId`。`ConvertRequest` / `DoResponse` 不改——Claude body 由 `RelayClaudeNative` 透传、响应由 controller 层 `doNativeClaude*` 解析标准 `anthropic.Response`，智谱返回标准 Anthropic 格式直接兼容。OpenAI 协议链路（v3/v4 + JWT）保持不变。机制通用，后续 Kimi/MiniMax/阿里同模式照搬。参照 new-api `zhipu_4v` adaptor。`go build ./... && go vet ./...` 通过。
- **关联计划**: `docs/plans/2026-08-20-zhipu-claude-protocol-dispatch.md`

### fix(user): GetSelf 兜底生成邀请码，修复 billing 页邀请码不显示
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/user.go`
- **说明**: 老用户在 `aff_code` 生成逻辑加入前注册，该字段为空。`GetSelf`（`/api/user/self`）直接返回 `user.aff_code` 不兜底，导致 topup 页 `InviteCard` 的 `referralLink` 为空、一直显示 "Loading referral link..."。`GetAffCode`（`/api/user/aff`）本就有兜底生成逻辑，但 topupPage 用的是 GetSelf。现 GetSelf 复用同样兜底：`aff_code` 空 → `GenerateUniqueAffCode` 生成 + `Update` 落库，保证 `/api/user/self` 返回的 user 一定有邀请码。生成只在首次（空时）触发，之后走 DB。
- **关联计划**: 无

### feat(stripe): 下单前限制 pending 订单数，防反复点击刷单
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `model/topup.go`、`controller/topup_stripe.go`
- **说明**: `RequestStripePay` 此前每次调用都直接创建 pending 订单 + Stripe Checkout Session，无按用户限制。恶意脚本可绕过前端 `isSubmitting` 防抖反复调 `/api/user/stripe/pay` 堆积 pending。额度安全不受影响——pending 不入账，且 Stripe session 24h expired 后 webhook 自动关单——但可堆积订单、浪费 Stripe API。新增 `CountPendingTopUp(userId)`，下单前查 pending 数，**≥5 拒绝**。按 `user_id` 限制不靠 IP，换代理绕不过。查询失败 fail open（记日志继续），不阻断正常充值可用性。CriticalRateLimit 仍按 IP 限流（200/200min）作为第一道闸门。
- **关联计划**: 无

### feat(stripe): 充值回跳成功提示 + 交易记录收据链接
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `controller/topup_stripe.go`、`model/topup.go`、`model/topup_stripe.go`、`model/topup_stripe_net_test.go`、`docs/plans/2026-08-20-stripe-receipt-and-paid-redirect.md`（新增）、前端 `linkinfra-web` 对应文件
- **说明**: 实测生产 $10 支付宝充值链路正常（session complete、`balance_transaction.net=941` → 到账 4,705,000 quota），但暴露两个前端体验问题。

  **① 支付成功后无反馈**。前端 `window.open` 新 tab 支付，Stripe 跳 `success_url` 回 `/dashboard/topup`，但该页不检测回跳参数——不弹"成功"、不刷新余额/记录。现 `genStripeCheckoutLink` 的 success_url 拼 `?paid=1`；`page.tsx` 接收 `searchParams` 传给 `TopupPageView`；`topupPage.tsx` 接收 `paid` 渲染新建的 `PaymentSuccessIndicator`（client）——`useEffect` 弹 toast + `router.refresh()` 刷新服务端数据 + `replaceState` 去掉 `?paid` 防刷新重复。**支付宝异步 processing 卡住本身是 Stripe 端等回调，前端不改**；`complete` 后会跳转。

  **② 交易记录页缺 Stripe 收据链接**。`TopUp` 加 `ReceiptUrl` 字段（GORM AutoMigrate 加列 `varchar(512)`，**生产 master 节点重启触发迁移**）；`fetchStripeNetAmount` 扩展返回 `charge.receipt_url`（charge 已 expand，字段就在上面，stripe-go 字段名 `ReceiptURL`）；`CompleteStripeTopUpFromCheckout` 加 `receiptUrl` 参数经 `completeTopUpOrder` 的 `receiptOverride` 写入；`transaction-history.tsx` 加「Receipt」列，`success` 且有 `receipt_url` 的展示「View receipt」外链。`completeTopUpOrder` 加 `receiptOverride *string` 参数，易支付/管理员补单不受影响。
- **关联计划**: `docs/plans/2026-08-20-stripe-receipt-and-paid-redirect.md`

### fix(security): 屏蔽后端内嵌 React UI，根路径改为返回纯 JSON
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `router/web-router.go`、`router/main.go`、`.env.example`、`docker-compose.yml`、`docker-compose.deploy.yml`、`docs/plans/2026-08-20-block-backend-ui.md`（新增）
- **说明**: 后端启动后根路径 `/` 仍暴露内嵌的 React 管理控制台 UI（`web/default`），公网可直接访问。根因是 `router/main.go` 沿用上游"master 节点忽略 `FRONTEND_BASE_URL`、强制服务内嵌 UI"逻辑，而本部署是单 master + 独立 Next 前端，该逻辑把 compose 配好的 `FRONTEND_BASE_URL` 清空，导致 `SetWebRouter` 照常服务 UI、`NoRoute` 还把任意非 `/api`、`/v1` 路径回吐 index.html。现 `SetWebRouter` 不再挂 `static.Serve`/gzip/Cache/GlobalWebRateLimit，`NoRoute` 对 `/api`、`/v1` 前缀仍调 `controller.RelayNotFound`（OpenAI 风格 404），其余路径返回 `200 {"message":"Welcome to the LinkInfra API!"}`（仿 https://api.openai.com/ 根路径）。`router/main.go` 删掉 master 忽略与 301 跳转分支，直接调 `SetWebRouter`。`FRONTEND_BASE_URL` 已废弃，`.env.example` 与两个 compose 同步更新注释。**安全性**：经 gin v1.9.1 源码确认 `router.Use` 只影响调用之后注册的路由，`/api`、`/v1`、`/dashboard` 路由在 `SetWebRouter` 之前已用 `router.Group(...).Use` 固化 handler 链，删这 4 个 engine 级 `Use` 对 API 零影响；`/api` 限流本就是路由级挂的。**验证**：`go build ./... && go vet ./...` 通过。
- **关联计划**: `docs/plans/2026-08-20-block-backend-ui.md`

### refactor(stripe): 下线 StripeUnitPrice 配置，改按 Stripe 净收金额充值额度
- **分支**: `main`
- **类型**: refactor
- **涉及文件**: `common/config/config.go`、`model/option.go`、`router/api-router.go`、`controller/topup_stripe.go`、`model/topup_stripe.go`、`model/topup.go`、`docs/plans/2026-08-16-remove-stripe-unit-price.md`（新增）、`docs/plans/2026-08-16-stripe-net-amount-topup.md`（新增）、前端仓库 `linkinfra-web` 对应文件
- **说明**: 两项 Stripe 充值链路优化。

  **① 删除冗余 `StripeUnitPrice` 配置（前后端）**。该值只剩"前端预览金额展示"作用，既不影响实际收款（由 `StripePriceId` 单价 × quantity 决定），也不影响入账额度（由 `amount × QuotaPerUnit` 决定）。已确认 Stripe 后台单价 $1/unit，`amount` 即美金，预览接口 `/api/user/stripe/amount` 与配置项 UI 一并下线，前端 "You pay" 直接显示 `amount`。

  **② webhook 改按扣手续费后的净额充值额度**。原 webhook 用 `amount_total`（毛额）回写订单但额度仍按 `topUp.Amount`（数量）算，与实际收款脱节。现改为取 `balance_transaction.net`（= `amount - fee`，已扣 Stripe 手续费）作为额度基准，路径：`checkout.session.completed` → `payment_intent` → `latest_charge` → `balance_transaction`。`completeTopUpOrder` 新增 `quotaOverride` 参数，仅 Stripe 净额路径使用，易支付/管理员补单不受影响。拿不到 `balance_transaction`（异步支付方式罕见）时 webhook 返回 503 让 Stripe 重试，幂等由 `status != pending` 早退保证。**影响**：用户充 $10 到账额度从 $10 等值降为净收金额等值（约 $9.41，手续费由用户额度承担）。
- **关联计划**: `docs/plans/2026-08-16-remove-stripe-unit-price.md`、`docs/plans/2026-08-16-stripe-net-amount-topup.md`

## 2026-08-02

### chore(deploy): 凭据移出受跟踪的 compose；补 .env.example 与两个必需的部署变量
- **分支**: `main`
- **类型**: chore
- **涉及文件**: `docker-compose.yml`、`.env.example`（新增）、`.gitignore`
- **说明**: 准备部署时核查配置，发现三个问题。

  **① `docker-compose.yml` 里有真实生产凭据且受 git 跟踪**。`SQL_DSN` 的 MySQL 密码与 `REDIS_CONN_STRING` 的 Redis 密码都是明文，`git ls-files` 确认该文件受跟踪，最早进入历史是 `295efde`。**这两套凭据应视为已泄露**（仓库已推送到 GitHub）。本次把值改为从 `env_file: .env` 读取，`.gitignore` 增加 `.env.*` 并用 `!.env.example` 放行模板；全仓已无其它硬编码凭据（`docker-compose.长响应配置示例.yml` 用的是占位符）。**历史里的记录本次未清**——需要 `git filter-repo` 重写历史，而轮换密码比清历史更实际，已告知用户。

  **② `NODE_TYPE=master` 缺失会让全新库一张表都不建**。`model/main.go:110` 的整段迁移被 `if !config.IsMasterNode { return db, err }` 门住，而 `IsMasterNode` 只在 `NODE_TYPE == "master"` 时为真。原 compose 没设这个变量 —— 现有部署能跑是因为库早已被迁移过，但全新 PG 库启动后会报 `no such table: users`（验证 P0 修复时实际踩到过），且本轮新增的 provider id 唯一索引也不会创建。已在 compose 里显式设上并注释说明多实例时只有一个设 master。

  **③ 不设 `FRONTEND_BASE_URL` 会服务内嵌的老 React UI**。这里**更正上一轮的一处判断**：之前记为"`web/build` 只有 `.gitkeep`，三套内置 UI 从未被编进二进制"—— 那对本地构建成立，但 `Dockerfile:29` 会先用 node:16 把 `web/default` 构建到 `/web/build` 再 `COPY` 进 Go 构建目录被 `//go:embed` 打包，所以 **Docker 镜像里老 UI 是存在且会被服务的**（`router/main.go` 在 `FRONTEND_BASE_URL` 为空时走 `SetWebRouter`）。而这套 UI 仍在调 `07f11f8` 已下线的路由（`web/default/src/components/utils.js:4` 调 `/api/oauth/state`、`GitHubOAuth.js:17` 调 `/api/oauth/github`），直接访问后端域名并在老 UI 上点 GitHub 登录会 404。已在 compose 里设上该变量指向 Next 前端。

  **`.env.example`** 覆盖 `SQL_DSN`（PG 为推荐、注明 MySQL 上部分唯一索引不生效）、`REDIS_CONN_STRING`、`SESSION_SECRET`（不设则每次重启登录态全失效）、`OAUTH_LOGIN_SECRET`（含 fail closed 的理由与"前端侧绝不能加 `NEXT_PUBLIC_` 前缀"的警告）、`ALLOWED_ORIGINS`（含为何它**不** fail closed 的取舍）、`FRONTEND_BASE_URL`。

  **验证**：`git check-ignore` 逐个确认 `.env`/`.env.production`/`.env.local` 被忽略而 `.env.example` 受跟踪；compose 经 `yaml.safe_load` 校验合法，`environment` 段已无明文密码，`env_file`、`NODE_TYPE=master`、`FRONTEND_BASE_URL` 均就位。
- **关联计划**: 无（配置整理，见 `docs/邀请码接入与OAuth安全加固-2026-08-02-miss.md` 的上线清单）

### fix(security): provider id 加部分唯一索引；CORS 按路径分派，堵掉凭证跨站读取
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `model/migration_provider_id_unique.go`（新增）、`model/migration_provider_id_unique_test.go`（新增）、`model/main.go`、`middleware/cors.go`、`middleware/cors_test.go`（新增）、`router/main.go`、`router/api-router.go`、`router/dashboard.go`、`router/relay-router.go`、`controller/oauth_login.go`、`controller/github.go`、`controller/google.go`
- **说明**: 上线前把 P2 里两项**与上线时机相关**的做掉，另两项（handler 去重、username 约束收口）纯内部质量，放到上线后。

  **① provider id 部分唯一索引**。选在上线前做的理由是时机：现在库是全新的，加索引就是一次纯 schema 变更、零数据风险；等真实用户进来后再加，得先找出重复的 `github_id`/`google_id` 行、决定怎么合并才能建索引，成本差一个数量级。**必须是「部分」索引**（`WHERE <col> <> ''`）—— 邮箱注册用户这两列都是空串，普通唯一索引会让第二个邮箱注册用户直接插不进去。为什么需要它：controller 层是「先查再建」，两个并发请求可以同时查空、同时建号各拿一份注册赠额，路由上的 `CriticalRateLimit` 只把窗口变窄、没关掉它，DB 唯一索引是唯一能真正关掉的东西。PG 与 SQLite 原生支持带 WHERE 的部分索引，MySQL 不支持（要靠生成列绕，代价与收益不匹配）那里只告警。**email 故意不加**：`Register` 从来不校验 email 唯一，加约束会让「同邮箱注册第二个账号」这个既有行为突然开始失败，而那条路径的危害已经在上一轮的 `ResetUserPasswordByEmail` 里堵住了。有重复数据时列出重复值、跳过该索引、**不返回 error**（索引建不上通常要人工决定怎么合并，不该让服务起不来）。

  加了索引之后竞态失败方会拿到 `duplicate key`，不能报给用户 —— 他只是点了一次登录。新增 `insertOAuthUserHandlingRace`：识别到唯一冲突就重查一次，登进另一个请求刚建好的账号。**这里踩过一次**：`IsDuplicateProviderIdError` 第一版只匹配索引名，而 PG 报**索引**名（`...unique constraint "idx_users_github_id_unique"`）、SQLite 报**列**名（`UNIQUE constraint failed: users.github_id`）完全不提索引 —— 测试立刻在 SQLite 上跑红（索引生效了，但竞态恢复不触发）。现在两种都认，且认列名时额外要求文本含 `unique`/`duplicate`，否则任何提到 `github_id` 的无关错误都会被误判。

  **② CORS 按路径分派**。`/api/*` 走 session cookie，而原实现是 `AllowOriginFunc` 恒 true + `AllowCredentials: true`：rs/cors 在这种配置下把请求的 Origin **原样回显**（不是 `*`），浏览器**会**接受这种组合 —— 任何网站都能带着已登录用户的 cookie 读走他的 API key、额度、日志。回 `*` 反而会被浏览器拒掉，所以"原样回显"才是危险的那种。改为按认证方式分派：`/api/*`（cookie）走 `ALLOWED_ORIGINS` 白名单 + credentials；`/v1/*` 与 `/dashboard/*`（`TokenAuth` Bearer）保持 origin 开放但 **`AllowCredentials: false`** —— 浏览器不会自动附 Bearer token 所以 CSRF 与凭证盗读都不成立，而这是个 API 网关，用户在自己网页里直接调 `/v1/chat/completions` 是正常用法，收紧会直接打断他们。

  **结构上差点写错**：最初给每棵路由树各挂一个 CORS，但 `SetApiRouter`/`SetDashboardRouter`/`SetRelayRouter` 拿到的是**同一个** `*gin.Engine`，里面的 `router.Use(...)` 都注册到全局 —— 三个 CORS 会依次跑过每个请求；非预检下后者覆盖前者的 header，而预检（OPTIONS）下 rs/cors 直接 `abort`，于是**第一个**注册的决定了所有路径的预检结果，给 `/api/*` 的严格白名单会连带把 `/v1/*` 的浏览器调用者全部挡掉。改为 `SetRouter` 里注册唯一一个 CORS、内部按路径分派，三处原有的 `router.Use(...CORS())` 全部移除。**未配置 `ALLOWED_ORIGINS` 时退回宽松 + 大声告警，不 fail closed** —— 与 `OAUTH_LOGIN_SECRET` 的取舍不同：那个只影响 OAuth 登录一个入口且防的是仅凭公开信息就能完成的账号接管，而 CORS 配错会让整个管理后台立刻不可用，比维持现状更糟。origin 精确匹配（大小写、尾斜杠容错），**不做通配子域**：`*.example.com` 很容易实现成前缀/后缀匹配从而把 `evil-example.com`、`example.com.evil.net` 一起放进来。

  **验证**：`build`/`vet`/`test` 全绿（**15** 包）。新增 14 项测试 —— model 侧 7 项（多个空 provider id 能并存、重复被拦、幂等、有重复数据时不返回 error 且不影响另一索引、重复检测忽略空串、错误识别覆盖 PG/SQLite 两种文本 + 2 个反例、索引 SQL 必须带 WHERE），middleware 侧 7 项（真实 gin engine + httptest：白名单内外、`/v1/*` 开放但无 credentials、**预检按路径分派**、未配置时不锁死、origin 归一化、相似域名反例）。端到端（临时 sqlite 库，未触碰 `one-api.db`）：启动日志确认尾斜杠被归一化；索引落库确认为部分索引；`/api/status` 白名单内有 ACAO+credentials、`evil.example.net` **无 ACAO**；`/v1/models` 第三方 origin 有 ACAO 无 credentials；`/v1/chat/completions` 的 **OPTIONS 预检**第三方 origin 放行（严格版没泄漏到公共路径）；3 个邮箱注册用户全部成功、库里 provider id 全空的 4 个（部分索引正确放行多个空值）；**10 个并发请求同时用同一个新 github_id 登录 → 全部成功且都落到同一个 id、零 duplicate key 报错，DB 里只有 1 个账号、只发 1 份赠额**。

  **顺带**：`gofmt -w router/*.go` 修掉了 `relay-router.go` 里 4 行既有的格式问题（3 行注释对齐 + 1 行行尾空白），与本次改动无关。
- **关联计划**: `docs/plans/2026-08-02-p2-unique-index-and-cors.md`

## 2026-07-31

### fix(security): 修 code review 发现的 8 个缺陷，其中认证绕过为零凭证账号接管
- **分支**: `main`
- **类型**: fix
- **涉及文件**: 后端 `common/config/config.go`、`controller/oauth_login.go`、`controller/github.go`、`controller/google.go`、`controller/oauth_secret_test.go`（新增）、`controller/oauth_login_test.go`、`model/user.go`、`main.go`；前端 `~/Desktop/linkinfra-web` 的 `auth.config.ts`、`hooks/use-system-config.ts`、`lib/aff-code.ts`、`sections/auth/user-auth-form.tsx`、`sections/topup/invite-card.tsx`
- **说明**: 上线前对本轮全部改动做 8 角度对抗性 review，存活 8 项，其中 3 项是本轮改动自己引入的回归。

  **P0-1 认证绕过（既有漏洞，本轮让它更易利用）**：`POST /api/{github,google}/login` 只挂了 `CriticalRateLimit`，handler 把 body 里的 provider id 直接当身份主键查库，不校验任何凭证。实测受害者以 `github_id=583231` 注册后，`curl -X POST /api/github/login -d '{"id":"583231",...}'` 返回 `success=true` 与 `access_token`，再用该 session 请求 `/api/user/self` 读出受害者 email/quota/aff_code —— GitHub 数字 id 是公开信息，**零凭证全量账号接管**。改动前按 body 里的 email 查同样可伪造，所以是既有缺陷，但本轮把 `github_id` 定为身份主键让利用更稳定；更关键的是**新增的 10 个测试全部直接构造 body，没有一个断言「未验证的 body 应被拒绝」**，缺口在测试里完全不可见 —— 上一轮验证了"身份识别是否正确"，没问"这个断言凭什么可信"。修法：前后端共享密钥，新增 `config.OAuthLoginSecret`（env `OAUTH_LOGIN_SECRET`）+ `verifyOAuthLoginSecret` 校验 `X-OAuth-Login-Secret` 头。用 `subtle.ConstantTimeCompare` 而非 `==`（后者按字节短路，可通过响应时间逐位爆破）；**未配置时一律拒绝（fail closed）** —— 放行的话漏配没有任何症状，线上会长期裸奔；前端用**不带 `NEXT_PUBLIC_` 前缀**的 env，带前缀会被内联进客户端 bundle 等于公开发布密钥。

  **P0-2 邀请链接指向后端地址（本轮引入的回归）**：`invite-card.tsx` 用 `server_address` 拼 `/sign-in`，但那是后端自身地址（被 doubao/kling 用来拼 provider 回调），前端地址是 `frontend_server_address`（`topup_stripe.go` 正在用它拼前端路由）。分域部署时邀请链接成了 `https://api.x.com/sign-in?aff=XXXX` → 打到 Go 服务 404，整条邀请拉新链路失效。讽刺的是改动前那段"坏"代码读的是从未被写入的 `localStorage['status']`，永远回落到 `window.location.origin` 恰好是对的 —— 本轮让配置生效反而激活了错误的变量。修法：`use-system-config` 增加 `frontendServerAddress`。

  **P0-3 GitHub 登录一上线即全部失败（本轮引入）**：`GitHubOAuthEnabled` 默认 false，而设置页没有这个开关的 UI（只有类型定义），本轮新增的开关检查会让 GitHub 登录全部被拒。修法：不改默认值（不该绕过管理员意图），改为启动时 `warnOAuthLoginConfig()` 把配置缺口喊到日志，并写进上线清单。

  **P1-4 DisplayName/Email 未收敛**：上一轮专门给 Username 加了 12 字符收敛并注释"超长会让用户在设置页无法自救"，但同一 struct literal 里的 `DisplayName`(max=20)、`Email`(max=50) 仍原样透传；`Insert` 不跑 Validate 所以能落库，而设置页保存走 `UpdateSelf` → `Validate.Struct` 会拒绝，用户改任何设置（含首次设置密码）都被一个自己没填过的字段挡住。修法：`truncateRunes` 按 rune 截断 DisplayName（保留前缀而非丢弃），email 超长则留空。

  **P1-5 email 可重复 + 密码重置无 LIMIT**：改为按 provider id 认人后建号分支不再检查 email 占用，而 email 列只有普通 index，`ResetUserPasswordByEmail` 是无 LIMIT 的 UPDATE，一次找回会把所有同 email 账号的密码一起改掉。修法双层：`resolveOAuthEmail` 在 email 超长或已属于他人时留空（用户之后可走 `/api/oauth/email/bind` 自绑），回填路径走同一函数；`ResetUserPasswordByEmail` 改为先 Pluck 出 id，命中多行时拒绝并报错，让问题显式暴露而非静默改掉一批账号。

  **P1-6 邀请码 cookie 从不清除**：老后端的 `clearAffCodeSession` 职责在 session 通道下线后没人接，新 cookie 有 30 分钟 max-age 但从不清 —— 共享设备下后一个注册者会被计入同一邀请人。修法：新增 `clearAffCode()`，邮箱注册成功后（客户端）与 `withAffCode` 读到即消费（服务端 best-effort，OAuth 登录后用户落在 /dashboard 而非登录页，客户端清除不会执行）两处调用；顺带修掉 `handleUserRegister` **不看返回值、注册失败也照样调 signIn** 的问题。

  **P1-7 给死代码加了修正与注释**：`FillUserByGitHubId`/`FillUserByGoogleId`/`IsGitHubIdAlreadyTaken`/`IsGoogleIdAlreadyTaken` 在 `07f11f8` 后已零调用方，但上一轮选择"修判断 + 加注释"而非删除，且计划文档给的理由是"旧路径仍在用" —— 而路由删除与该修正在同一 diff 里，这句话落地即不成立。修法：删掉四个，`GetUserByXxxId` 作为唯一入口；顺带把 `IsUsernameAlreadyTaken` 从 `Find(&User{})`（SELECT * 拉含 password hash 的全部列）换成 `Limit(1).Count()`。

  **P1-8 decodeURIComponent 未防护**：`readAffCodeCookie` 直接 decode，畸形百分号编码抛 `URIError` 会从 onSubmit 冒出去让注册请求发不出、用户点按钮毫无反应；而 `persistAffCode` 写入时并不 encode，读写不对称。修法：去掉 decode（邀请码限定 `[A-Za-z0-9_-]`，encode 本就恒等），正则提到模块级。

  **验证**：后端 build/vet/test 全绿（14 包），前端 tsc/lint/build 全绿。新增 4 项密钥测试，先跑红复现绕过再修 —— 过程中发现自己的测试辅助有坑：`postOAuth` 会自动附上配置的密钥，用它测"攻击者不带密钥"实际模拟的是合法前端，必须用 `postOAuthWithSecret(..., "")`。端到端（临时 sqlite 库，未触碰 `one-api.db`）：重放此前成功的攻击返回 **401**、错误密钥 401、正确密钥正常登录、未配密钥 503 且启动日志告警；68 字符 email + 32 字符昵称 → display_name 截断到 20、email 留空；用已存在 email 走 OAuth 建号后同 email 仍只 1 行；邀请关系防回归（登录 4 次仍 1 个账号、`inviter_id` 正确）。

  **上线必做**：① 两侧配置同一个 `OAUTH_LOGIN_SECRET`（前端不加 `NEXT_PUBLIC_` 前缀），不配则 OAuth 登录 503；② `PUT /api/option/` 显式启用 `GitHubOAuthEnabled`；③ 前端 `NEXT_PUBLIC_API_BASE_URL` 指向真实后端；④ 后台配置 `frontend_server_address`；⑤ 用真实 GitHub 账号带邀请链接走一次注册验证 `inviter_id`（cookie 中转依赖 `SameSite=Lax`，本地无法自动验证）。
- **关联计划**: `docs/plans/2026-07-31-code-review-fixes.md`

## 2026-07-31

### refactor(oauth): 下线老的 OAuth 重定向流程，解除「必须先填 ClientId」的启用死锁
- **分支**: `main`
- **类型**: refactor
- **涉及文件**: `router/api-router.go`、`controller/github.go`、`controller/google.go`、`controller/aff.go`、`controller/aff_test.go`、`controller/option.go`、`controller/oauth_login_test.go`
- **说明**: 承接前一条（OAuth 改用 provider id 认人）里记为 P2 的遗留问题。净删 610 行。

  **① 下线老的 OAuth 重定向流程**。删掉 5 条路由（`/oauth/state`、`/oauth/{github,google}`、`/oauth/{github,google}/callback`）与对应 handler（`GithubOAuth`、`GithubOAuthCallback`、`GitHubBind`、`getGitHubUserInfoByCode`、`GenerateOAuthCode`、`GoogleOAuth`、`GoogleOAuthCallback`、`GoogleBind`、`GetTokenByCode`、`GetGoogleUserInfoByToken`）及其专用 struct。**动机是它与新路径的 `github_id` 语义冲突**：老流程存 `githubUser.Login`（GitHub 登录名），新路径存 next-auth 的数字 id，同一列两种语义，并存会让同一个 GitHub 账号在两条路径下被认成两个人 —— 而前一条改动让身份识别依赖了这一列。删除前已确认前端（`linkinfra-web`）对这些端点零引用，且这些 handler 只被路由和彼此调用。顺带清掉了老流程里那个「注册成功后发信失败就静默 `return`、不给前端任何响应」的 bug（原 `google.go:213`），以及 `GoogleOAuthCallback` / `GithubOAuthCallback` 里 `google<id>` 与 `github_<id>` 两种不一致的用户名前缀。

  **② 解除 GitHub / Google 登录的启用死锁**（实际 blocker）。`controller/option.go` 的 `validateOptionUpdate` 要求「启用 `GitHubOAuthEnabled` 前必须先填 `GitHubClientId`」，但前端设置页**只有类型定义、没有这两个输入框**（`lib/types/systemSettings.ts` 有 `GitHubClientId`，`sections/` 下无任何渲染）—— 管理员在 UI 上永远填不了 ClientId，也就永远无法启用 GitHub 登录。而前一条改动刚给 `GitHubLogin` 加了 `GitHubOAuthEnabled` 开关检查，两者叠加会让 GitHub 登录**彻底不可用**。这个校验在新架构下本就过时：code 交换由 next-auth 完成、凭证也由它持有，后端只接收已认证的用户信息，自身用不到 ClientId/ClientSecret。移除该校验（配置项本身保留，前端类型里还引用着）。这个 blocker 是在上一轮端到端验证时撞出来的。

  **③ 清掉随之变成死代码的邀请码 session 通道**。`readAffCode` 原本是「查询参数优先、session 兜底」的双通道，session 通道专为老回调流程设计（回调 URL 由 OAuth 提供商拼装、前端无法附参，只能靠 `/api/oauth/state` 预先寄存）。老流程下线后没有任何地方再往 session 写邀请码，通道永远取不到值 —— 留着是「看起来还有用的死代码」，最容易误导后来人。`readAffCode` 收敛为单参数、删除 `clearAffCodeSession` 与 `affCodeSessionKey`，`aff_test.go` 同步收敛（6 个 case → 4 个）。注意 `setupLogin` 仍然使用 session 写登录态，所以 `oauth_login_test.go` 的 session 中间件必须保留，只更正了注释里过时的理由。

  **验证**：`go build ./...`、`go vet ./...`、`go test ./...` 全绿（14 包）。端到端（临时 sqlite 库，未触碰仓库里的 `one-api.db`）：5 条老路由全部返回 **404**；保留的 `/api/github/login`、`/api/google/login`、`/api/oauth/email/bind` 均正常；**不填 ClientId 直接启用两个 OAuth 开关成功**（修复前被拒）。回归确认前一轮的修复未被破坏：同一 `github_id` 登录 4 次仍只有 1 个账号、邀请人只返现 1 次（额度 11000 = 5000 注册赠额 + 3000 + 3000，两个被邀请人各一次），邮箱注册的 `aff_code` 通道仍生效，昵称 `guest one` 收敛为 `guestone`，被封禁用户仍被拦。
- **关联计划**: `docs/plans/2026-07-30-oauth-provider-id-identity.md`（P2 遗留项 ①③ 已在此条完成）

## 2026-07-30

### fix(oauth): OAuth 登录改用 provider id 认人，堵掉可无限刷额度与封禁绕过
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/github.go`、`controller/google.go`、`controller/oauth_login.go`（新增）、`controller/oauth_login_test.go`（新增）、`controller/testutil_test.go`（新增）、`model/user.go`
- **说明**: 接完邀请码后对 GitHub / Google / 邮箱三条注册路径做对抗性审查，发现 `POST /api/{github,google}/login`（next-auth 实际走的那条）**只用 email 识别用户，完全不用 `github_id` / `google_id`** —— 这两列以及 `FillUserByGitHubId`、`IsGitHubIdAlreadyTaken` 都存在，但只被老的 `*OAuthCallback` 流程使用。`GetUserByEmail` 对空 email 返回 error，而调用方把 error 一律当「用户不存在」去建号，由此派生出一串缺陷，每个都先写失败测试复现再修：

  **P0-1 可无限刷额度（资金）**：GitHub 用户不公开邮箱时 email 为空 → 每次登录都建新号 → 每次都发一份注册赠额、邀请人每次都拿一份邀请奖励。实测（赠额 5000 / 邀请人 3000 / 被邀请人 1000）同一个 `github_id` 带邀请码登录 3 次：建 3 个账号、白拿 18000、邀请人 +9000。`model.Insert` 的发放逻辑无条件执行，所以次数无上限。**修复后：建 1 个账号、拿 6000、邀请人 +3000。**

  **P0-2 封禁完全绕过**：已存在用户分支不检查 `Status`。实测把用户置为 `status=2` 后走 OAuth 仍返回 `success=true` 并拿到 session 与 access_token（`GithubOAuthCallback` 有这个检查，新路径漏了）。

  **P1-1 静默账号接管**：`email` 列只有普通 index、**没有唯一约束**，可存在多个同 email 用户，`GetUserByEmail` 用 `First` 取 id 最小的那条。实测一个陌生 Google 账号用相同 email 登录，登进了受害者账号，并把其 `username` 改成自己的 display name、`google_id` 写成自己的。

  **P1-2 昵称撞名导致老用户永久登不进**：更新分支 `Username: user.Name` 直接覆盖，撞唯一索引就 `UNIQUE constraint failed: users.username` 且每次登录都撞；不撞也会把用户自己改过的用户名重置成 OAuth 昵称。

  **P1-3 不检查任何开关**：新路径完全不看 `RegisterEnabled` / `GitHubOAuthEnabled` / `GoogleOAuthEnabled`，管理员关闭注册后照样能注册。

  **P1-4 username 校验被绕过**：邮箱注册有 `validate:"max=12"`，OAuth 路径实测落库过 28 字符含空格的 `'Zhang Weiming Very Long Name'` —— 这类用户之后进设置页保存资料会被 `Validate` 卡住且无法自救。

  **修法**：身份主键改为 provider id。新增 `model.GetUserByGitHubId` / `GetUserByGoogleId`，**不复用 `FillUserByGitHubId`** —— 后者把 `First` 的 error 完全丢掉并 `return nil`，找不到记录时交回一个 `Id=0` 的空 User，据此 `setupLogin` 会建出 id=0 的 session。查询区分 `ErrRecordNotFound` 与真实 DB 故障，后者不再被当成「用户不存在」而去建号。新增 `controller/oauth_login.go` 放共用逻辑：`generateOAuthUsername` 把昵称收敛成 `[A-Za-z0-9_-]` 并截断到 12 字符，撞名或为空时回退 `gh<id>`/`gg<id>`（前缀故意用两字母而非 `github_`，后者加 6 位 id 就超 12 了），原始昵称完整保留在 `display_name`；`loginExistingOAuthUser` 检查 `Status`、**不覆盖 username/display_name**（那是用户资产，OAuth 只拥有 provider id 和 email），只在本地 email 为空时补 email 且失败不阻断登录。顺带修 `IsGitHubIdAlreadyTaken`/`IsGoogleIdAlreadyTaken`/`IsUsernameAlreadyTaken` 的 `RowsAffected == 1` → `> 0`：这几列都没有唯一约束，同一值存在两行时原判断返回 `false`，调用方会当成「未被占用」继续建号，越建越多。

  **产品决策**（已与用户确认）：OAuth 只认 provider id，**不做 email 自动关联** —— 邮箱注册过的老用户首次用 OAuth 会得到一个新账号，用这个代价换彻底关掉接管面。

  **验证**：新增 10 项 controller 层测试（起真实 gin engine + session 中间件，httptest 打完整请求），每项都先在旧实现上复现缺陷；`go build`/`go vet`/`go test ./...` 全绿（14 包）。另用**临时 sqlite 库**（未触碰仓库里的 `one-api.db`）起真实服务重跑全部 6 个场景，逐条从缺陷行为转为预期行为。

  **遗留（P2，本轮未修）**：① `github_id` 一列两种语义 —— `GitHubLogin` 存 next-auth 的数字 id，`GithubOAuthCallback` 存 `githubUser.Login`（登录名），两条路由都仍注册着，同一 GitHub 账号走不同路径会被认成两个人；本轮让身份识别依赖这一列，**建议下线未使用的旧路由**。② `github_id`/`google_id`/`email` 都没有唯一约束，本轮靠「先查再建」在应用层保证，并发仍有竞态窗口（路由上有 `CriticalRateLimit()` 缓解），根治需要部分唯一索引（空串不能参与）。③ `GoogleOAuthCallback` 发信失败静默 `return` 不给前端响应。④ `Insert` 的邀请奖励非事务且丢弃错误。
- **关联计划**: `docs/plans/2026-07-30-oauth-provider-id-identity.md`

### feat(invite): 前端接入邀请码，补齐 OAuth 与邮箱注册两条注册路径
- **分支**: `main`
- **类型**: feat
- **涉及文件**: 均在**前端仓库** `~/Desktop/linkinfra-web` —— `lib/aff-code.ts`（新增）、`sections/auth/user-auth-form.tsx`、`auth.config.ts`、`sections/topup/invite-card.tsx`、`next.config.js`。后端仓库仅文档。
- **说明**: 后端在 `5e6cc86` 修好了 OAuth 邀请关系并给出前端契约，但前端一行都没接 —— 线上实际状态是**所有注册渠道的邀请关系全部丢失**，邀请人既拿不到注册奖励也拿不到后续充值返现。本次发现是三个独立的洞：① `auth.config.ts` 调 `/api/{github,google}/login` 没带 `aff_code`；② 邮箱注册 body 里没有 `aff_code` 字段；③ `invite-card.tsx` 生成的邀请链接指向**不存在的 `/register` 路由**，落地即 404。

  **架构约束**：前端是 Next.js 14 + next-auth 5.0.0-beta.27，OAuth 跳转由 next-auth 接管，后端 `GET /api/oauth/{provider}/callback` 根本不参与 —— 所以后端契约的**方式 A（`/api/oauth/state?aff=` 寄存 session）在这个架构下用不上**（后端该通道保留不动，对上游老 React 前端仍有效），只能走方式 B 的 query 参数。而 `signIn` 回调是服务端代码、跑在 `/api/auth/callback/{provider}` 里，邀请链接 URL 上的 `?aff=` 那时已经丢了，因此新增 **cookie 中转**：`UserAuthForm` 落地时把 `?aff=` 写进 cookie，`auth.config.ts` 的 `withAffCode()` 用 `next/headers` 的 `cookies()` 读回拼成 `?aff_code=`。

  **关键点**：两条注册路径读邀请码的方式**不一样**，混用会造成「接口返回成功但 `inviter_id` 是 0」这种最难发现的静默失败 —— OAuth 走 **query 参数 `aff_code`**（`controller/aff.go:30` 的 `readAffCode`），而邮箱注册读的是 **JSON body 的 `aff_code` 字段**（`controller/user.go:175`，**完全不看 query**，所以靠 `ApiHandler` 的 query 透传是传不进去的）。URL 上对用户暴露的参数名仍是 `aff`，只在传给后端时才改叫 `aff_code`。其余：`cookies()` **只能在回调函数体内调，绝不能提到模块顶层** —— `middleware.ts` 也 import 这份 config 且跑在 Edge runtime，顶层调用会炸掉整个中间件；cookie 的 `SameSite` **必须是 `Lax`**，它要在从 GitHub/Google 顶层导航回来的请求上被带回，`Strict` 会拦掉；`sanitizeAffCode` 限定 `[A-Za-z0-9_-]{1,32}`（对齐后端 `GenerateUniqueAffCode` 与 `varchar(32)`）不是防御性冗余，邀请码来自 URL 且要拼进 `document.cookie`，`?aff=x; path=/; domain=evil.com` 可以污染 cookie 属性。不做 cookie 清理：`signIn` 回调返回的是 next-auth 自己构造的 redirect，`cookies().delete()` 不保证生效，靠 30 分钟 max-age 过期即可 —— 残留无害，后端只在**新用户注册**分支用 `inviterId`，已存在用户登录（含 setting 页的 GitHub 绑定）不受影响。

  **顺带修掉的既有隐患**：`invite-card.tsx` 的 `getServerAddress()` 读 `localStorage` 的 `'status'`，而**本仓库从没有任何地方写入过这个 key**（上游老 React 前端的遗留约定），所以后台配了 `server_address` 也不生效、永远落到 `window.location.origin` —— 改用 `useSystemConfig()`；`user?.aff_code || 'CODE'` 的占位符会让用户复制到一条必然失效的链接，改为未就绪时禁用 Copy 按钮。`handleUserRegister` 原本标注 `z.infer<typeof formSchema>` 但实际传的是另一种结构（已有的类型谎言），补 `RegisterParams` 并保持字段可选 —— **没有用 `?? ''` 兜成空串**，那会改变发给后端的 JSON（`undefined` 被 `JSON.stringify` 省略 key，空串会真的传过去，两者在后端校验路径不同）。

  **验证**：`tsc --noEmit` / `lint` / `build` 全绿（middleware 78.7 kB 无 Edge runtime 报错）。用**临时 sqlite 库**（未触碰仓库里的 `one-api.db`）起后端做端到端：注册邀请人 A（id=2, `aff_code=Recm`）后，邮箱注册走 body、OAuth 走 `?aff_code=` 两条路径的 `inviter_id` **都正确落为 2**；无邀请码与无效邀请码两个反例均为 0 且不阻塞注册。`/register?aff=Recm` → 307 到 `/sign-in?aff=Recm`（参数保留）。`lib/aff-code.ts` 补 19 项单元验证，含 cookie 属性注入、换行注入、超长、相似前缀误匹配（`not_aff_code=WRONG`）等边界，全过。**未能验证**：真实 OAuth 往返需要真实凭证与外网回调，本地无法自动完成 —— 链路两端都已验证，中间依赖 `SameSite=Lax` 的语义，建议上线后用真实 GitHub 账号走一次注册并查 `users.inviter_id` 确认。

  **教训**：`npx tsc --noEmit | head -20` 的 exit code 来自 `head`，会掩盖失败 —— 本轮曾因此误判一次「类型检查通过」，实际有 5 个 `string | undefined` 错误。tsc 必须重定向到文件再看 exit code。
- **关联计划**: `docs/plans/2026-07-30-oauth-invite-frontend.md`

## 2026-07-29

### feat(flux): flux / replicate 生成图片自动转存 Cloudflare R2
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `common/cloudflare/r2.go`、`common/cloudflare/r2_mirror.go`、`common/cloudflare/r2_mirror_test.go`、`relay/channel/flux/mirror.go`、`relay/channel/flux/mirror_test.go`、`relay/channel/flux/adaptor.go`、`controller/flux_reconciler.go`
- **说明**: BFL 与 Replicate 返回的图片 URL 都有时效（约 10 分钟 / 1 小时），过期后 `images.store_url` 与 `images.result` 里的链接全部失效。新增 `cloudflare.MirrorImageURLToR2`（下载上游图片 → 上传 R2）与 `flux.MirrorResultURL`（带短路与降级的业务封装），在**全部 5 个成功落点**落库前把 URL 换成 R2 永久链接：`handleReplicateSuccess`（同步路径，转存后才返回客户端，因此客户端首次拿到的就是永久 URL）、`handleSuccessCallback`（BFL webhook）、`HandleReplicateCallback`（Replicate webhook）、`applyFluxBFLSuccess` 与 `applyFluxReplicateSuccess`（对账兜底）。两个 BFL 路径特意**先改 `Result.Sample` 再 marshal**，否则 `store_url` 是 R2 但 `result` JSON 里仍是临时 URL，客户端读到的还是会过期的那个。

  **风控细节**：**必须配置 `CfFilePublicUrl` 才会转存**——R2 的 S3 API Endpoint 不支持匿名 GET，用它拼出的 URL 需要 SigV4 签名，把上游当下可用的临时链接换成它等于制造永久 401 死链，比不转存更糟（`controller/fileGo.go` 里硬编码的 `pub-*.r2.dev` 正说明本部署的公共访问必须走独立域名）。其余：下载 25s／上传 30s 独立超时，总预算 `MirrorTotalBudget`=81s；体积上限 32MB，`io.LimitReader(max+1)` 判超限；下载走专用 `http.Client`，**不复用 `util.HTTPClient`**（后者超时由 `RELAY_TIMEOUT` 控制，可能被配成无超时导致挂死），并显式设 `Proxy: http.ProxyFromEnvironment`——手写 `Transport` 不继承 `DefaultTransport` 的代理支持，漏掉会让依赖出口代理的部署 100% 转存失败且只在日志可见；带浏览器 UA/Accept 头避免被图片 CDN 当爬虫拦截；仅网络错误与 5xx 重试 1 次，4xx 立即失败；URL scheme 限 http/https；拒绝 `text/html`/`application/json` 等 Content-Type，避免把上游过期错误页当图片存下来。**关键点**：`context.WithoutCancel` 只在 `MirrorResultURL` 一层做——内层若各自 detach 会剥离 deadline，让总预算变成拦不住任何操作的摆设；而完全不 detach 则客户端断连会中断转存。

  **顺带修掉的既有隐患**：`generateFileUUID` 原本只拼时间戳，而 Windows 时钟粒度可达毫秒级，对账器 50 并发时会生成相同对象键、后写入者静默覆盖前者的图片（改用 `crypto/rand`）；`putObject` 每次调用都 `LoadDefaultConfig`（扫环境变量、读 `~/.aws/*`、非 AWS 环境还可能探测 IMDS）并新建 Transport（连接无法复用），改为按配置快照缓存 `*s3.Client`；R2 配置项是可被后台选项运行时改写的全局变量，改为一次性快照，避免并发配置变更让对象写进旧 bucket 而 URL 按新 bucket 拼出。

  **一致性修复**：`from_source=true` 的两条查询路径（`QueryResult` / `queryReplicateResult`）原本直接透传上游临时 URL，而库里已是永久 URL，同一接口在 `from_source` 开关下会返回两种寿命不同的链接——改为优先用 `StoredSampleURL(taskID)` 覆写响应。`handleReplicateSuccess` 里 `duration` 改在转存**之前**定格，否则转存耗时会污染 `total_duration` 代表的上游出图耗时。对账器新增 `fluxInflight` 按 task_id 去重：转存最长 81s 而 tick 每 30s 一次且记录在 CAS 落库前仍非终态，会被重复选中并发下载同一张图。三处逐字重复的 `{id,status:"Ready",result:{sample}}` 构造收口为 `BuildReadyResultJSON`。

  **降级与幂等**：R2 配置不全、未配公共域、URL 已指向本端 R2、下载或上传失败 → 原样返回上游 URL，任务仍算成功（上游图确实生成了，计费照旧），只记日志。无独立开关；无 schema 变更，`detail` 字段仍保留含原 URL 的上游原始响应。`IsR2URL` 按 host 边界匹配，避免 `cdn.example.com` 的前缀把 `cdn.example.com.evil.net` 误判成自己的域而跳过转存。
- **关联计划**: `docs/plans/2026-07-29-flux-r2-mirror.md`

### fix: code review 修掉 8 个真实缺陷
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/verification.go`、`common/redis.go`、`controller/aff.go`、`model/aff_commission.go`、`model/quota_convert.go`、`model/option.go`、`model/log.go`、`model/ability.go`、`model/cache.go`、`model/channel.go`、`model/redemption.go`、`model/token.go`、`model/topup.go`、`model/user.go`、`model/dialect.go`（新增）
- **说明**: 对本轮全部改动做对抗性 code review，每个缺陷都先写出失败的测试证明其存在再修。**安全类**：① `GeneratePassword`（忘记密码流程，生成的 8 位密码直接写库并邮件发给用户）用 wall-clock 播种的 `math/rand`，实测第 2 次调用就与第 1 次生成完全相同的密码，改用 `crypto/rand`；② 四个邀请查询接口的分页无上限，`?pagesize=10000000` 可让数据库尝试返回千万行，加 `affMaxPageSize=100` 钳位。**资金与数据类**：③ `GrantCommission` 把 `GetGroupConfigByKeyTx` 的所有 error 都当「配置缺失」吞掉，包括表不存在这类真实故障——在 PG 上事务失败后进入 aborted 状态，吞掉错误会让调用方以一个与根因无关的错误失败，改为只在 `ErrRecordNotFound` 时降级；④ `QuotaPerUnit` 校验 trim 了但落库存的是未 trim 原值，粘贴 `" 500000"` 会「保存成功但汇率永远改不动」且每次重启静默失败；⑤ `fillHourlyData` 用 `=` 应为 `+=`，新 SQL 按桶起点分组（含日期）比旧的小时标签键更细，跨天同小时会后者覆盖前者静默丢数据；⑥ 金额换算用截断而非四舍五入，实测 514 个常见金额中 11 个（2.1%）单向少给用户（`.2` 得 4099999 而非 4100000），两处改用 `math.Round`。**PG 兼容类**：⑦ PG 的 `LIKE` 区分大小写而 MySQL/sqlite 不区分，新增 `likeOp()` 方言辅助，6 个文件 14 处搜索改用 ILIKE；⑧ `user.go` 的 PG 分支直接砍掉了 id 搜索（在 PG 上按 ID 搜不到人且不报错），统一改用 `helper.String2Int`。另修 `FindEnabledModelsByGroup` 的 `DISTINCT + ORDER BY`（只在 PG 报错）、`ability.go`/`cache.go` 三处 `rand.NewSource` 残留（上轮只 grep 了 `rand.Seed`）。同时补了 `PreviewLevelRecalc` 与 `RecalcUserLevel` 的一致性测试（两份独立实现的等级判定，漂移会让运营照着错误的影响面做决策），覆盖 11 个边界场景与 1 个混合场景。
- **关联计划**: 无

## 2026-07-28

### fix(invite): OAuth 注册不再丢失邀请关系
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/aff.go`、`controller/aff_test.go`、`controller/github.go`、`controller/google.go`
- **说明**: GitHub / Google 的四个注册点（`GitHubLogin`、`GithubOAuthCallback`、`GoogleLogin`、`GoogleOAuthCallback`）此前全部硬编码 `Insert(0)`，通过 OAuth 注册的用户邀请关系直接丢弃——邀请人既拿不到注册奖励，也拿不到该用户后续所有充值的返现。新增双通道邀请码解析 `readAffCode`/`resolveInviterId`：**查询参数优先、session 兜底**。两个通道各覆盖一条流程——`POST /api/{provider}/login` 是前端直传、没调过 `/api/oauth/state` 所以 session 里没有邀请码；`GET /api/oauth/{provider}/callback` 的回调 URL 由 OAuth 提供商拼装、前端无法附加参数，只能走 session（顺带让邀请码不进网关/CDN 日志）。`/api/oauth/state` 现接收 `?aff=xxx` 并寄存进 session（参数名与注册页 URL 上的 `aff` 一致，前端可直接透传），注册成功后清除以免同一浏览器后续操作误用陈旧邀请码。**关键点**：四处都必须同时设置 struct 的 `InviterId` 字段**并且**传 `Insert(inviterId)`——`model.Insert` 只用参数发放奖励、不回填该字段，只做后者会造成「奖励发了但 `users.inviter_id` 是 0」，而 `GrantCommission` 读的是 `invitee.InviterId`，后续所有充值返现永远不触发，是个看起来能用的半修。`controller/user.go` 的 `Insert(0)` 不动（管理员手工创建用户本就不该有邀请人）。

  **前端契约**（`~/code/ezlinkai-web` 二选一即可）：方式 A 调 `GET /api/oauth/state?aff=<邀请码>`，之后回调自动从 session 取回；方式 B 调 `POST /api/{github,google}/login?aff_code=<邀请码>`。两者同时提供时查询参数优先；邀请码无效时按无邀请人处理，不阻塞注册。
- **关联计划**: `docs/superpowers/plans/2026-07-28-oauth-invite-relation.md`

### refactor: 移除内置前端与 i18n 里全部微信相关代码
- **分支**: `main`
- **类型**: refactor
- **涉及文件**: `web/default/`（5 个）、`web/air/`（6 个，含删除 `WeChatIcon.js`）、`web/berry/`（8 个，含删除 `WechatModal.js` 与 `assets/images/icons/wechat.svg`）、`i18n/en.json`
- **说明**: 承接上一条（后端微信移除），清掉仓库内剩余的微信引用。三套内置主题分别移除：微信登录按钮与扫码 Modal、微信绑定入口、`WeChatAuthEnabled` 开关与 WeChat Server 三个配置输入框、`Home` 页的「微信身份验证」行、`EditUser`/`TableRow` 的 `wechat_id` 展示、以及相应的 state/handler/import；`web/air` 另移除注释块里的微信支付按钮；`web/berry` 的 `useLogin.js` 删除 `wechatLogin` 并同步返回值、`config.js` 移除 `siteInfo` 的两个微信字段。`i18n/en.json` 从 651 个 key 降到 631（grep 出 23 行但含 3 组重复键）。**验证**：用 esbuild `--loader:.js=jsx` 对全部 17 个改动文件做 JSX 语法校验且改动前已建立基线，无 error；`WeChatIcon`/`WechatModal`/`wechat.svg` 的残留引用为 0；`i18n/en.json` 经 `JSON.parse` 验证合法并逐 key 比对确认删除精确；后端 `go build`/`go vet`/`go test`（11 包）全绿。**未改动**：`request.sh` 里一篇新闻正文提到「微信公众号」，与微信登录无关。
- **关联计划**: 无

### refactor: 移除微信登录相关的全部后端代码
- **分支**: `main`
- **类型**: refactor
- **涉及文件**: `controller/wechat.go`（删除）、`router/api-router.go`、`common/config/config.go`、`model/option.go`、`controller/option.go`、`controller/misc.go`、`model/user.go`
- **说明**: 后续不再采用微信登录，清理整条链路：删除 `controller/wechat.go`；移除 `/api/oauth/wechat` 与 `/api/oauth/wechat/bind` 两条路由；移除 `WeChatAuthEnabled`/`WeChatServerAddress`/`WeChatServerToken`/`WeChatAccountQRCodeImageURL` 四个配置变量及其 `OptionMap` 初始化、`updateOptionMap` 分支与启用校验；`/api/status` 不再返回 `wechat_qrcode`/`wechat_login`；移除 `User.WeChatId` 字段与 `FillUserByWeChatId`、`IsWeChatIdAlreadyTaken`。**数据库**：GORM 的 AutoMigrate 从不删除列，因此移除字段不会动到已有数据，`users.wechat_id` 会成为孤立列；本次目标库是全新 PG 库，该列根本不会被创建，若要在存量库清掉需手工 `ALTER TABLE`（由用户决策）。`options` 表里残留的 `WeChat*` 配置行同理无害。**未改动**：`web/air`/`web/berry`/`web/default` 三套内置前端有 18 个文件引用微信，但 `web/build` 只有 `.gitkeep`、这三套主题未被编译进二进制（生产前端是外部构建产物，实际前端在 `~/code/ezlinkai-web`），改它们是纯 churn；`i18n/en.json` 的微信文案属历史遗留，全仓 Go 代码不引用该目录。
- **关联计划**: 无

### fix(invite): 修随机串重复、邀请码碰撞、注册赠额漏记 gift_quota
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/helper/helper.go`、`common/helper/random_test.go`、`model/channel.go`、`model/user.go`、`model/user_aff_test.go`、`controller/user.go`
- **说明**: **① 根因：`GetRandomString` 连续调用返回相同结果**。`common/helper` 里 `GenerateKey`/`GetRandomString`/`GetRandomNumberString` 每次调用都执行 `rand.Seed(time.Now().UnixNano())`，`init()` 里还有一次。Windows 时钟精度约 0.5~15ms，同一 tick 内的多次调用拿到相同种子、返回完全相同的串（实测连续 5 次 `GetRandomString(4)` 全部返回 `"CXo1"`）。实际影响：`aff_code`（有 uniqueIndex）同 tick 注册撞码致后者注册失败；`appOrderId`（充值订单号，也是邀请返现的幂等键 `source_no`）撞号致第二笔订单被误判为 webhook 重放而跳过返现；OAuth `state`（CSRF 防护参数）撞值；多 Key 渠道的随机选 key 退化成固定值、负载全压一把 key。Go 1.20+ 全局 rand 已自动播种、`rand.Seed` 已废弃且会切出无锁快路径，删掉全部 Seed 调用并加回归测试守住。**② 邀请码没有碰撞重试**：即使随机串修好，62^4 空间按生日问题在约 4800 个用户时仍有 50% 碰撞概率。新增 `GenerateUniqueAffCode`（先查再取，每 3 次失败加长一位），`Insert` 与 controller 的懒生成路径都改用它；残留的先查再插竞态已在注释中说明。**③ 注册赠额漏记**：`Insert` 里三笔注册奖励只加 `quota` 不加 `gift_quota`，导致「累计获赠」偏小。新增 `IncreaseUserQuotaAndGift` 一条 SQL 更新两列（刻意不走 `BatchUpdateEnabled`，那个机制只处理 `quota` 一列）。
- **关联计划**: 无（P1–P4 的收尾）

### fix(db): 行锁改用 clause.Locking，并修 Redis 辅助函数的空指针 panic
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `model/topup.go`、`model/topup_stripe.go`、`model/redemption.go`、`model/topup_complete_test.go`、`common/redis.go`
- **说明**: **① 行锁此前根本不存在**：三处充值/兑换用的 `Set("gorm:query_option", "FOR UPDATE")` 是 GORM v1 的 API，v2 里只往 Statement settings 存了个值、不生成任何 SQL（实测 `ToSQL` 输出裸 SELECT），并发全靠事务内的 status 判断兜底。改用 `clause.Locking{Strength: LockingStrengthUpdate}`，无需方言分支——sqlite 驱动的 `"FOR"` ClauseBuilder 注释 `SQLite3 does not support row-level locking` 后直接 return（已实测静默剥离），PG 无覆盖走默认渲染 `FOR UPDATE`，MySQL 的覆盖只改写 `SHARE`。**② Redis 辅助函数会 panic**：写回归测试时发现 `common.RedisEnabled` 默认值是 `true`，只有 `InitRedisClient()` 发现没配 `REDIS_CONN_STRING` 才置 false；而 `RedisSet`/`RedisGet`/`RedisDel`/`RedisDecrease` 四个裸函数直接 `RDB.Set(...)` 没有 nil 检查，任何在 `InitRedisClient()` 之前或没走完整启动流程的场景调用都会空指针 panic。同文件的 `RedisLockAcquire`/`RedisLockRelease`/`RedisIncrMod` 本就是 `!RedisEnabled || RDB == nil` 双条件守卫，只有这四个漏了，已补齐。**③ 补测试**：`completeTopUpOrder` 此前零测试覆盖，而 P3 往里加了 `topup_quota` 累加与返现发放——正是这个缺口让上述 panic 一直没被发现。新增两条测试覆盖 Stripe Checkout 完整入账链路与管理员补单不返现的分支。
- **关联计划**: 无（PG 兼容专项的后续）

### fix(pg): PostgreSQL 兼容性修复（15 处 / 9 个文件）
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `model/channel.go`、`model/topup.go`、`model/user.go`、`model/ability.go`、`model/model_metrics.go`、`model/log.go`、`model/redemption.go`、`model/charge_config.go`、`model/order.go`
- **说明**: 本项目的 PG 分支此前从未被真正验证过——`AutoMigrate` 的第一张表（`Channel`，`type:mediumtext`）就会失败。修复三类问题：**① 三个启动阻断点**：`mediumtext`/`longtext` 在 PG 不存在（PG 只有 `text`，无长度分级）；`Quota`/`UsedQuota` 是 Go `int64` 却标 `type:int`，PG 的 4 字节 int 装不下 `main.go:39` 给 root 账号写的 `500000000000000`，root 用户建不出来（顺带修掉 MySQL 上的静默截断，并与 P2 的 `gift_quota`/`topup_quota` 对齐）。**② 反引号与保留字**：`ability.go:37/235` 硬编码反引号且没用同函数 `:24-29` 已备好的 `groupCol` 分支（选渠道是核心路径，PG 上等于服务不可用）；`charge_config.go:21` 的 `order`；`channel.go:331` 漏掉的 `keyCol` 分支。**③ 方言语义**：`Ability.Enabled`/`Log.IsStream` 是 Go `bool` → PG `boolean`，与 `0`/`1` 比较报 `operator does not exist`；PG 不支持 `UPDATE t JOIN` 且 `SET` 子句不允许表限定名，原代码把 MySQL 与 PG 归为一类，已拆成独立分支；`ifnull` → `COALESCE`；`HOUR(FROM_UNIXTIME())` 改为「减取模得桶起点」（没用 `(x % 86400) / 3600`，因为 MySQL 的 `/` 是浮点除法、三库结果不一致），小时换算与零填充移到 Go 侧，顺带修正了原实现用数据库服务器时区、而调用方用 UTC 的时区错配；用户输入的字符串比给 int 列改用 `helper.String2Int`。**⚠️ 本机无 docker/psql，未能在真实 PG 上端到端验证**，正确性依赖静态判断与 PG 语义的硬事实，上线前需在真实 PG 实例上按计划文档末尾的 6 项清单验证。
- **关联计划**: `docs/superpowers/plans/2026-07-28-postgres-compat.md`

### feat(invite): 邀请返现查询接口
- **分支**: `worktree-p4-api`
- **类型**: feat
- **涉及文件**: `model/aff_query.go`、`model/aff_query_test.go`、`controller/aff.go`、`controller/aff_test.go`、`router/api-router.go`
- **说明**: 新增 4 个只读查询接口供前端（`~/code/ezlinkai-web`，独立仓库）对接：`GET /api/user/aff/stats`（邀请汇总：邀请码、人数、已充值人数、累计返现、当前等级与返现比例）、`GET /api/user/aff/records`（返现明细分页，按时间倒序，已冲正记录也返回以便用户看到「这笔为什么被扣回」）、`GET /api/user/invitees`（被邀请人分页）、`GET /api/aff/report`（管理员全局报表：发放/冲正总额、因邀请人余额不足没扣回的差额、Top 推广人排行）。前三个接口的被邀请人用户名一律脱敏（保留首尾、中间打星，按 rune 处理避免中文乱码），返现明细投影成 DTO 而非直接返回 model 结构体，避免暴露 `source_no`、`inviter_username` 等内部字段。列表用 `[]T{}` 初始化而非 nil，防止前端拿到 `null`。端到端验证（临时 sqlite + 真实 HTTP 服务）确认：四个接口均返回 `success:true`、`zhangsan → z******n`、`王小明同学 → 王***学`、`ab → **`、已冲正记录出现在明细但不计入累计收益、分页 `total` 不受当前页影响、管理员报表不脱敏、gin 无路由冲突（仓库已有 `/api/affinity` 组）。本文件同时是 `controller` 包的第一个测试。
- **关联计划**: `docs/superpowers/plans/2026-07-27-invite-commission-p4-api.md`

### fix(runway): 修 Runway 图像扣费日志成本显示为实际 1/10
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/controller/directvideo.go`
- **说明**: `directvideo.go:746` 的除数误写为 `5000000`（多一个零），而 `$1 = 500000 quota`，导致 Runway 图像生成的扣费日志把成本显示成实际的十分之一。同文件的 Runway 视频段（`:777`）一直是正确的 `500000`，两处相差一个零、肉眼极难发现。实际扣除的 quota 正确，仅日志字符串错——属展示与对账问题而非计费问题，但会让用户看到错误成本、财务对账偏差 10 倍。该 bug 曾记录于 `docs/superpowers/plans/2026-04-25-runway-rewrite.md:450` 但未修复。
- **关联计划**: 无

### fix(config): QuotaPerUnit 拒绝非法值，避免充值静默入账 0 quota
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `controller/option.go`、`model/option.go`、`model/option_quota_test.go`
- **说明**: `model/option.go` 中 `config.QuotaPerUnit, _ = strconv.ParseFloat(value, 64)` 丢弃了错误。管理员在后台输入框里填入非数字时 `QuotaPerUnit` 会静默变成 0，之后所有充值入账 0 quota（被 `AmountToQuota` 的守卫拦下），而消费侧硬编码的 `500000` 仍照常扣费——用户付了钱拿不到额度还继续被扣。该风险是 P1 放大的：P1 之前 `charge_order.go` 硬编码 `500000`，改该配置对那条链路无效；P1 之后两条充值链路都真正跟随它。加两道防线：`validateOptionUpdate` 挡住 API 入口（非数字或 ≤ 0 直接拒绝），`updateOptionMap` 从 DB 加载时保留旧值并告警（DB 可能被手工改过）。测试覆盖 5 种非法输入与 3 种合法输入。
- **关联计划**: 无

### feat(level): 新增 `--preview-levels` 只读预览等级重算影响面
- **分支**: `main`
- **类型**: feat
- **涉及文件**: `model/user_level_preview.go`、`model/user_level_preview_test.go`、`common/init.go`、`main.go`
- **说明**: P3 上线后 `RecalcUserLevel` 会在每笔充值后自动跑，而历史上的 `UserLevelUpgrade` 因两处 bug 从未生效，意味着会有一批用户被补到本该早就到达的等级、折扣随之变低，此前无法在改动发生前评估影响面。新增只读的 `PreviewLevelRecalc`，按与 `RecalcUserLevel` 完全一致的判定逻辑输出变更总数、`from -> to` 分布与最多 20 条样本；严格不写用户表、不写日志、不动缓存（测试中有专门断言守住）。CLI 开关 `--preview-levels` 在 DB 初始化之后、Redis/缓存预热/定时任务/HTTP 服务启动之前打印报告并退出。端到端验证（临时 sqlite、6 个用户）正确识别 3 个应升级用户且运行后库中分组全部未变；该验证同时实证了 P3 的两处设计生效——`charge_orders` 表不存在时回填跳过而非崩溃、第二次运行不再重跑回填。
- **关联计划**: 无（P3 的运维配套）

### feat(invite): 按等级返现的核心逻辑与充值链路接入
- **分支**: `worktree-p3-logic`
- **类型**: feat + fix
- **涉及文件**: `model/user_level.go`、`model/aff_commission.go`、`model/migration_topup_quota.go`、`model/topup.go`、`model/charge_order.go`、`model/order.go`、`model/main.go`、`controller/stripeCharge.go`、`controller/cryptoPay.go`
- **说明**: 实现 `RecalcUserLevel`（按 `topup_quota` 取满足门槛的最高等级，只升不降，门槛并列时取 `sort_order` 较小者）、`GrantCommission`（在充值事务内按邀请人等级发放返现，`source_no` 唯一索引保证 Stripe webhook 重放幂等；除唯一键冲突外的错误回滚整笔充值以保证最终一致，仅分组配置缺失时降级为不返现）、`ReverseCommission`（退款冲正，余额不足扣到 0 绝不产生负余额，差额记入 `reversed_quota` 并告警）。两条 Stripe 链路接入返现与 `topup_quota` 累加，事务提交后刷新 Redis 余额缓存、等级变化时失效分组缓存。`topup_quota` 历史回填从 P4 提前到本期，使 P3 自身安全可上线而不依赖部署顺序。同时修四个 bug：① 删除从未生效过的 `UserLevelUpgrade`（条件写成 `totalQuota <= levelMap[nextLevel]` 导致跨级充值不升级，且 `StripeCallback` 调用点从无登录态的 webhook context 取 userId 恒为 0）；② `stripeChargeRefund` 原本只改订单状态，既不扣回充值方的 `quota`/`topup_quota`（余额与等级虚高）也不冲正返现（「充值→拿返现→退款」可免费套利）；③ `stripeChargeSuccess` 事务闭包内三处误用全局 `DB` 而非 `tx`，改单状态、订单详情、账单状态的写入不在事务里、回滚时不会被撤销；④ 管理员手工补单原会与 Stripe 走同一入账路径，现用 `manualOtherJSON == ""` 闸门排除其计入 `topup_quota` 与返现（运营白送的额度不应白送两次）。删除 `UserLevelUpgrade` 时发现加密货币路径的 userId 来自 `response.UserId`（真实值）、升级确实在跑，为避免功能回退，在加密货币入账中补上 `topup_quota` 累加与等级重算（该渠道仍不接返现，`source_type` 已预留扩展位）。`model` 包测试 22 个全部通过。
- **关联计划**: `docs/superpowers/plans/2026-07-27-invite-commission-p3-logic.md`

### fix(test): 修复 3 个既有失败测试，`go test ./...` 恢复全绿
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `common/image/image_test.go`、`relay/channel/anthropic/beta_test.go`、`relay/channel/kling/util_test.go`
- **说明**: 三个失败均为测试自身写错、被测代码正确，且在基线 commit `e84f162`（本轮改动介入之前）实测确认为既有失败，与邀请返现体系无关。① kling `TestGetModelNameFromRequest` 传 `model` 键，但 Kling API 用 `model_name`（`adaptor.go:73-82` 注入 `model_name` 后 `delete(model)`），修正键名并补「只有 model 字段必须取不到」的契约用例与类型不匹配用例；② anthropic `TestFilterBetaFlags` 仍断言 Vertex 允许 `files-api`，而该 flag 已于 2026-06-11 从白名单移除，属改代码未改测试，改为断言 reject 并补 `fast-mode` 用例以保住两个白名单的差异覆盖；③ `common/image` 四个测试依赖 5 个 Wikimedia URL，其中 `2560px-Gfp-wisconsin...jpg` 因站点限制缩略图尺寸返回 HTTP 400、原图路径亦 404，而测试既不检查 `StatusCode` 又用 `assert` 而非 `require`，导致 HTML 错误页被喂给 `image.Decode` 后对 nil 结果调 `Bounds()` 触发 panic，炸掉整个测试二进制并吞掉同包其它测试结果。改为完全离线：jpeg/png/gif 用标准库现场编码（尺寸各异且非正方形，宽高颠倒必被断言抓到），webp 内嵌 34 字节 fixture（`x/image/webp` 仅有解码器，代价是尺寸仅 1×1），URL 分支改用 `httptest` 本地 server 以保住 `IsImageUrl` 内容嗅探与 `GetImageSizeFromUrl` 的覆盖，断言全部换为 `require`。全仓已无测试发起真实外网请求；耗时 1.3s → 0.13s。
- **关联计划**: 无

## 2026-07-27

### fix(topup): 统一充值金额换算口径并修复邮件金额 bug
- **分支**: `worktree-p1-foundation`
- **类型**: fix + 测试基础设施
- **涉及文件**: `model/testutil_test.go`、`model/quota_convert.go`、`model/quota_convert_test.go`、`model/charge_order.go`、`model/order.go`、`model/topup.go`
- **说明**: 为 model 包建立 in-memory sqlite 测试基座（此前该包零测试）。新增 `AmountToQuota` 作为金额→quota 的唯一换算入口，替换 `charge_order.go:200` 与 `order.go:82` 中硬编码的 `500000`——此前管理员修改后台 `QuotaPerUnit` 对这两条链路无效，与 `topup.go` 口径不一致。同时修复 `order.go:81` 用 `:=` 在事务闭包内遮蔽外层 `addAmount`，导致加密货币充值成功邮件金额恒为 $0 的问题。
- **关联计划**: `docs/superpowers/plans/2026-07-27-invite-commission-p1-foundation.md`

### feat(invite): 邀请返现体系数据模型与后台配置
- **分支**: `worktree-p1-foundation`
- **类型**: feat + fix
- **涉及文件**: `model/user.go`、`model/group_config.go`、`model/aff_commission.go`、`model/log.go`、`model/cache.go`、`model/main.go`、`controller/group_config.go`
- **说明**: 为按等级返现的邀请体系铺设数据结构。`users` 新增 `gift_quota`/`topup_quota` 两个只增的累计字段（用 bigint 避免现有 `Quota` 字段 `type:int` 在 MySQL 上 32 位溢出的问题，且不改动任何扣费链路）；`group_configs` 新增 `commission_rate`（默认 0，即返现全局关闭）与 `upgrade_threshold`（沿用原硬编码 levelMap 并补 Lv6）；新建 `aff_commission_records` 明细表，`source_no` 唯一索引保证 Stripe webhook 重放幂等，`rate`/`inviter_group`/用户名均为快照以保证历史记录可对账。同时修两个 bug：`controller/group_config.go` 三个 handler 只改内存不持久化 `GroupRatio` 导致重启配置漂移；`InitGroupConfigs` 用 `for range map` 分配 `sort_order` 导致每次全新部署等级排序随机（后续等级判定要用 `sort_order` 做门槛并列时的取值依据）。
- **关联计划**: `docs/superpowers/plans/2026-07-27-invite-commission-p2-schema.md`

## 2026-06-11

### fix(anthropic): 更新 Vertex AI beta flags 白名单
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/anthropic/beta.go`
- **说明**: 移除 Vertex 白名单中 5 个对应功能在 Vertex 上不支持的 flag（`mcp-client` x2、`files-api`、`code-execution`、`skills`），新增 3 个已验证支持的 flag（`compaction`、`context-editing`、`fallback-credit`）。经官方文档交叉验证。
- **关联计划**: 无

## 2026-06-09

### fix(streaming): SSE ping 格式改为 Claude 官方格式
- **分支**: `main`
- **类型**: fix
- **涉及文件**: `relay/channel/common.go`, `relay/helper/common.go`, `relay/helper/stream_scanner.go`
- **说明**: 将 ping 心跳从 SSE 注释格式 (`: PING`) 改为 Claude 官方格式 (`event: ping\ndata: {"type": "ping"}`)，与上游 Claude API 透传的 ping 保持一致。同时将 stream_scanner 中部分 println 调试日志改为 logger 正式日志。
- **关联计划**: 无

### feat(streaming): 等待上游响应期间发送 SSE ping 保活
- **分支**: `stream-ping`
- **类型**: 新功能
- **涉及文件**: `relay/channel/common.go`
- **说明**: 借鉴 new-api 实现，在 `DoRequest` 中增加 pre-request ping 机制。当流式请求等待上游（如 Claude thinking）响应时，定期发送 SSE 注释 (`: PING`) 防止中间代理层（ALB/nginx）误判连接空闲并断开。stop 函数同步等待 goroutine 退出，避免与后续 StreamScannerHandler 产生并发写入竞态。
- **关联计划**: 无（小功能，直接实现）

### refactor(logging): 改用原始 JSON 记录 message_delta 事件
- **分支**: `main`
- **类型**: 重构
- **涉及文件**: `relay/controller/claude.go`
- **说明**: 将 Claude 流式响应中 `message_delta` 的日志从仅记录 `stop_reason` 改为打印完整原始 JSON，便于排查 usage、output_tokens_details 等信息。

### feat(logging): Claude 流式响应增加 stop_reason 日志
- **分支**: `main`
- **类型**: 新功能
- **涉及文件**: `relay/controller/claude.go`
- **说明**: 在流式处理中记录 Claude 响应的 stop_reason 和 OutputTokens，用于排查客户反馈的 output_token 异常问题。
