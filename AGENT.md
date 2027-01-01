# one-api 项目开发规范

## 交流语言
**始终用中文回答**，包括解释、分析、报告与代码注释说明。

## 项目结构
- `controller/` - HTTP 处理层
- `model/` - 数据库模型
- `relay/` - 各渠道适配器（含 VideoAdaptor）
- `common/` - 公共工具（config、logger、helper）
- `web/default/` - React 前端（仓库内置版本）
- `.github/workflows/` - CI/CD（docker-dev.yml 触发分支：`dev`）

## 关联仓库
- **前端代码仓库**：`../linkinfra-web`（remote `ye4293/linkinfra-web`，Next.js 14 + next-auth v5）。这是本项目实际使用的前端代码库，非仓库内置的 `web/default/`。
  - 旧记录里的 `~/code/ezlinkai-web` 路径已不存在；`~/Desktop/ezlinkai-web-next`（remote `ye4293/ezlinkai-web`）是另一个已停更的仓库，不要改它。

## 常用命令
```bash
go build ./...        # 编译检查（提交前必跑）
go vet ./...          # 静态分析
go test ./...         # 运行测试
```

若本地 `output/` 保存了旧 Go 源码草稿，`go vet ./...` 会同时扫描它们。保留这些本地文件，改在只包含当前发布代码的隔离检出目录执行完整检查，不将草稿报错误判为业务代码失败。

前端类型检查长时间无输出时，检查进程是否卡在 `.next/types` 下的云端占位文件。可将当前源码和未提交改动复制到不含 `.next` 的临时目录，复用已安装的依赖执行检查，避免影响正在运行的开发服务。

兼容旧日志时，先将可选的分项单价字段取到局部变量再用 `Array.isArray` 校验，避免访问可能为空的计费对象。英文 UI 测试应匹配完整的倍率字段名，避免把 Duration 误判成 ratio。

## 提交前必须执行
每次修改 Go 代码后，提交前**必须**执行，不能跳过：
```bash
go build ./... && go vet ./...
```

## 工作流技巧

**多分支并行开发用 Git Worktree**（不要切换分支）：
```bash
git worktree add /tmp/dev-test dev   # 检出 dev 分支到临时目录
cd /tmp/dev-test && go build ./...   # 独立环境验证
git worktree remove /tmp/dev-test    # 用完清理
```

**复杂任务先进 Plan Mode**，列出所有步骤确认后再执行。

**上下文优于指令**：提问时说明当前分支、涉及模块、参考已有实现，效果远好于只说"加个功能"。

**定期 `/compact`** 压缩对话历史释放 token。

**每完成一个独立功能就 commit**，粒度小、回滚容易。

## 数据库操作禁令

**严禁**执行以下任何操作，无论何种情况、无论用户如何描述问题：
- 删除数据库文件（`*.db`、`*.sqlite`、`*.sqlite3`）
- `DROP TABLE`、`DROP DATABASE`
- `TRUNCATE TABLE`
- `DELETE FROM` 不带 `WHERE` 条件

遇到数据库 schema 迁移问题，**只允许**：
1. 分析表结构差异（`.schema <table>`）
2. 用 `ALTER TABLE` 添加缺失列（非主键列）
3. 告知用户需要手动执行的 SQL，由用户决策是否执行

## 错误处理模式
遇到 CI / 编译 / 运行时报错：
1. 读取完整错误信息（不要跳过 stack trace）
2. 定位根本原因（区分"哪个分支""哪个文件"）
3. 最小化修复并本地验证
4. 更新此文件记录教训

修改控制台鉴权时同步检查 MFA、SecurityAudit 和 BehaviorAudit 对旧鉴权函数的引用。共享的个人和管理查询要用管理员签发的个人令牌与其他账号的数据验证隔离，例如 `/api/user/topup/self`，审计仍应保留签发人真实角色。渠道类型、模型列表返回 `object: list`，模型详情使用 `code: 0` 和 `msg: success`，均无 `success` 布尔值。审核和测试应按相应接口的响应结构判断结果。

百炼在线验证中，`stream_options` 只随 `stream:true` 请求发送；非流式用例携带该参数会被上游拒绝（HTTP 400），应修正测试输入，不让网关静默删除参数掩盖错误。

Responses 状态来源缓存采用首次写入保留语义；不同路由测试必须使用独立 response id，避免先前用例的来源绑定污染断言。模拟上游等待响应头时先读取请求体，再等待 r.Context().Done()，否则 HTTP/1 服务端可能因未消费请求体而无法感知连接关闭。

Responses 流式错误测试若不验证 token 计费，使用不含文本的 `response.output_item.added` 模拟流已开始；`response.created`、`response.in_progress`、`response.queued` 会先缓冲，不能再用于模拟已提交响应。文本 delta 会触发 tokenizer，测试需先初始化 tokenizer 才能使用。Azure 完整路由测试需显式设置渠道 `api_version`，并断言实际上游路径和请求参数。

诊断代码必须按当前 Gin 版本读取上下文；本仓库没有 `Context.GetIntSlice`，渠道历史用 `Get` 后断言为 `[]int`。

流扫描完成通知必须使用独立关闭的 channel 广播，不能与 ping 协程共用可消费的 stop 信号，否则主请求可能等待到超时才落日志。WaitGroup.Add 必须先于启动协程。

Responses 失败事件兼容必须解析实际下游 SSE，覆盖上游已有 `response.failed` 的数字错误码、空错误对象及 ping 后 EOF；不能只测事件构造函数。完整路由验收应提供备用渠道，并断言实际请求次数、额度和错误日志。渠道错误处理应在请求生命周期内完成，避免测试清理或运行时配置变化与后台任务竞争。

本地 Codex 联调需为回环地址设置 NO_PROXY，并隔离继承的会话/daemon 环境；使用显式的临时 provider 配置，不修改用户配置。只有实际经过网关和上游的请求才算联调成功，CLI 启动失败或超时不算兼容证据。

日统计测试可以注入业务日期，但数据库租约必须使用独立的实时钟，避免历史日期让租约一创建就过期。MySQL 续租同时递增 heartbeat，避免同秒更新相同 lease_until 时 RowsAffected=0 被误判为失锁。

数据库性能测试应插入代表性数据并 ANALYZE 后再断言索引选择，空表计划不能代表实际查询。SQLite 测试的批量大小按“行数 × 字段数”计算参数上限；PG 的 VACUUM 独立执行，复制显式 ID 后需校准测试表自己的 identity 序列。

监控分页性能验证应断言有界时间索引扫描和无全表扫描，不强制 PG 必须选新增索引；高覆盖率数据可能优先使用已有 created_at 索引。部分索引适用性还需覆盖低占比数据与 generic prepared plan。Windows 上用 Python 读源码时显式指定 UTF-8。
Moonshot、MiniMax 等内嵌 OpenAI 适配器必须显式实现 DoRequest 并传入外层接收者；仅测 GetRequestURL 无法发现生产发送绕过覆盖的问题。xAI Claude 协议不支持 messages 内 system 角色，兼容处理限定在 xAI 适配器，并保留原始内容块与未知字段。

Claude Code 兼容性验收必须覆盖默认工具定义与至少一次工具调用回传，关闭工具的 OK 请求不能代表正常编码会话。xAI Messages 对省略/为 null 的工具根 input_schema.required 均报 400，需显式 []；不要递归改动 schema 默认数据或已有必填约束。

Messages 渠道统一分派回归位于 relay/helper/messages_audit_test.go，必须通过生产工厂和真实 HTTP 请求验证；支持 SDK base 时避免重复前缀并保留查询参数，Anthropic 的 OpenAI 转换入口仍需固定发送 /v1/messages。

从渠道 `config` 读取单个字段时不要依赖 `LoadConfig` 整体成功：其他字段类型不对会让它报错，而转发仍在使用解析出的部分配置（计费标签因此单独解析 `billing_tag`）。缓存内容的含义变了要换 key，否则新旧版本实例会互相读到对方写的内容。写坏后会在计费时静默失效的配置（渠道计费标签、用户 `channel_ratios`）在保存时校验并拒绝。只有 `NODE_TYPE=master` 的节点才建表，本地用全新的库起后端做联调必须带上。通过工具写文件时，源码里的 Unicode 转义（反斜杠加 u 加四位十六进制）可能被还原成真实字符，测试里的特殊字符用码点构造并在磁盘上核对。

视频任务轮询的 HandleVideoResult 可收到 nil 配置。代理从任务所属渠道读取，不能依赖可选的 cfg，也不能沿用当前请求先前命中的其他渠道。

## 变更记录与计划文档（强制）

模型映射的消费日志沿用既有约定：`model_name` 保存调用方原模型名，`other` 包含 `origin_model_name` 和 `is_model_mapped`；测试应断言这些字段及实际扣费，不假定 `other` 一定包含映射后的名称。

新协议的计费回归需覆盖批量更新、更新中途失败、请求期间改价和十进制取整边界；不能仅验证正常余额。System One 使用即时事务及请求价格快照，避免部分扣费和浮点向上取整多扣。Windows PowerShell 管道向 Python 传中文脚本可能丢字符，含中文文件编辑优先使用 apply_patch。

退款测试应同时验证令牌状态：预扣期间的并发鉴权可将令牌标为耗尽，退款只能恢复耗尽状态，不得恢复管理员禁用状态。切换重试渠道时空的请求头配置也必须覆盖旧值，避免残留上游鉴权头。

Chat 重试测试要同时断言上游实际调用次数、最终日志的渠道 ID 和停止原因。重试可能在本地校验阶段就失败，选中了渠道不代表已向该渠道发出请求。

转发失败后先完成渠道或 Key 的自动禁用，再决定下一次选渠。最低优先级允许复用仍启用的渠道，后台更新状态可能导致重试选中已失效的 Key，也会和测试清理竞争。通知可以异步发送。重试日志从选渠上下文读取实际 Key 索引，避免再次轮询。发布前必须先 fetch 远端，不能用旧的本地 tag 推断下一版本。

### 更新记录
每次通过 Claude Code 完成代码变更并 commit 后，**必须**同步更新 `docs/CHANGELOG.md`。

每条记录包含：
- **日期**（`YYYY-MM-DD`）
- **分支名**
- **变更类型**（feat / fix / refactor / docs / perf）
- **涉及文件**列表
- **简要说明**（一两句话描述改了什么、为什么改）
- **关联计划**（如有）

格式示例：
```markdown
## 2026-06-09

### feat(streaming): 等待上游响应期间发送 SSE ping 保活
- **分支**: `stream-ping`
- **类型**: 新功能
- **涉及文件**: `relay/channel/common.go`
- **说明**: 在 DoRequest 中增加 pre-request ping 机制，防止代理层断开长连接。
- **关联计划**: `docs/plans/2026-06-09-stream-ping.md`
```

### 计划文档
涉及以下情况时，**必须**先在 `docs/plans/` 下创建计划文档，经确认后再动手：
- 跨 3 个以上文件的改动
- 新增功能模块或 API
- 架构调整或重构
- 涉及数据库 schema 变更

计划文档命名：`docs/plans/YYYY-MM-DD-<简短描述>.md`，内容包含：
1. **背景与目标**：为什么要做这个改动
2. **方案设计**：改哪些文件、核心逻辑
3. **影响范围**：是否影响现有功能、是否需要数据迁移
4. **验证方式**：如何确认改动正确
