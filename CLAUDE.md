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
- **前端代码仓库**：`~/Desktop/linkinfra-web`（remote `ye4293/linkinfra-web`，Next.js 14 + next-auth v5）。这是本项目实际使用的前端代码库，非仓库内置的 `web/default/`。
  - 旧记录里的 `~/code/ezlinkai-web` 路径已不存在；`~/Desktop/ezlinkai-web-next`（remote `ye4293/ezlinkai-web`）是另一个已停更的仓库，不要改它。

## 常用命令
```bash
go build ./...        # 编译检查（提交前必跑）
go vet ./...          # 静态分析
go test ./...         # 运行测试
```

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

### 教训记录
- **2026-11-29 谷歌登录每次都注册新账号**：next-auth 没有配置数据库适配器时，`user.id` 是每次登录随机生成的 UUID，provider 的账号 ID 在 `account.providerAccountId`。后端的回归测试用同一个固定 ID 登录两次，测不出 ID 会变；涉及另一个系统产生的值时，测试要用那个系统真实产生的值（前端测试直接运行安装的 `@auth/core` 的代码）。修这类跨仓库的字段时新增字段、旧字段保持原值，这样旧后端收到新请求时行为不变，前端先上线也不会把数据写坏。并发测试要在没有唯一索引的测试库上也跑一遍，这次由此发现“先按 ID 查、再找候选”两次读之间的窗口；这种窗口可以用 GORM 的回调在第二次读之前插入另一个请求的写入来确定地复现。说线上版本之前先查 `/api/status`：`v0.1.48` 打了 tag 三天，线上仍是 `v0.1.47`。
- **2026-11-26 令牌来源路由**：给接口返回的对象加字段时，先看现有前端怎么提交：令牌表单把读到的令牌整个带回 `PUT` 请求，所以“不带这个字段或为 null 就不改动”不够，提交的内容与已保存的相同也要当作没有修改，否则新列还不存在时（发布期间有实例先于主节点启动）编辑任何令牌都会失败。变异检查要把被改文件所在的包也跑上：只跑调用方的包时，被改包自己的单元测试守住的行为会被误报成存活。通用（非 systemone）、Claude、Gemini 三个重试循环在协程里处理渠道错误（`go processChannelRelayError`）：全链路测试收尾时要先等这些协程结束再还原全局的 `model.DB`，否则协程读到空的数据库会让整个测试进程崩溃；带 `-race` 时没有办法和它们同步，这类用例只能跳过（systemone 和 Responses 是同步处理的，不受影响）。测试进程不加载分词器，会走到预扣费的用例要打开 `config.ApproximateTokenEnabled`。
- **2026-11-12 等级迁移演练**：PostgreSQL 序列取值不会随事务回滚，演练需要检查序列状态，不能只比较业务表；迁移配置复用原 ID，缺失继承源时使用不冲突的负 ID。PGlite 的 `onNotice` 要传给 `exec` / `query`，构造函数不接收该选项，否则报告断言收不到 NOTICE。验证脚本在启动时读取 SQL 和手册，运行中更新这些文件后必须重新启动验证，避免仍用旧查询误报差异。
- **2026-11-12 对修复提交的第二轮复核**：`model.User.Update()` 是 GORM 的 `Updates(struct)`，结构体里所有非零字段都会写库。局部更新里把某个字段判为“没有提交”时，要同时清掉结构体里已经解析出的值，否则它绕过校验直接落库（请求体里同一个 key 出现两次、后一次是 `null` 就会这样）。修复和新加的行为用变异检查确认测试守得住：在仓库外生成去掉这处行为的源文件副本，用 `go test -overlay` 套上去，对应的测试应当失败。
- **2026-11-12 计费标签发布前审查**：从渠道 `config` 里读单个字段时不要依赖 `LoadConfig` 整体成功（其他字段类型不对会让它报错，而转发仍在用解析出的部分配置）；缓存内容的含义变了要换 key，否则新旧版本实例会互相读到对方写的内容；写坏后会在计费时静默失效的配置，在保存时校验并拒绝。另外，通过工具写文件时，源码里的 Unicode 转义（反斜杠加 u 加四位十六进制）可能被还原成真实字符，测试因此测不到转义写法；特殊字符用码点构造（Go 的 `string(rune(0x212A))`、JS 的 `String.fromCharCode`），并在磁盘上核对。
- **2026-11-11 本地起后端满屏 `no such table`**：只有 `NODE_TYPE=master` 的节点才执行 `AutoMigrate`。用全新的库在本地起二进制做联调时必须带上这个变量，例如 `NODE_TYPE=master SQLITE_PATH=<临时库文件> PORT=<端口>`；在仓库外的临时目录里运行，不要指向已有的数据库。

## 变更记录与计划文档（强制）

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
