# OAuth 登录改用 provider 的账号 ID，并让旧账号自动认回

- **日期**: 2026-11-29
- **状态**: 进行中
- **分支**: 后端 `fix/oauth-provider-account-id`（自 `v0.1.48`）；前端 `ye4293/linkinfra-web` 的同名分支（自 `origin/main`）
- **触发**: 线上一位用户在 Mac 上用谷歌注册（`gg21`），换到 Windows 用同一个谷歌账号登录后，每登录一次就多出一个新账号（`gg22`–`gg27`，都没有邮箱），回到 Mac 重新登录也进不了 `gg21`

## 背景与目标

### 根因

前端 `auth.config.ts` 的 `signIn` 回调把 next-auth 的 `user` 对象原样发给后端：

```ts
const params = { ...user };
fetch('/api/google/login', { body: JSON.stringify(params) })
```

next-auth（`@auth/core` 0.39.0 的 `lib/actions/callback/oauth/callback.js`）在没有配置数据库适配器时，把 `user.id` 设成 `crypto.randomUUID()`，每次登录都不同。谷歌账号真正的 ID（OIDC 的 `sub`）在 `account.providerAccountId` 里，前端从来没有用过这个字段。

后端自 `ec6c641`（2026-07-30，随 `v0.1.0` 上线）起按收到的 `id` 查 `google_id` / `github_id`。同一个人第二次登录时 `id` 变了，查不到，于是建新号。新号的邮箱留空，是因为邮箱已经属于第一个账号（`resolveOAuthEmail`）。

GitHub 登录是同一段写法，问题相同。

### 为什么之前没发现

- 第一次登录总是成功，之后 30 天靠 next-auth 的会话，不会再调后端。要等到换设备、退出登录或会话过期才出现。
- 后端的回归测试用同一个固定 ID 登录两次（`{"id":"gh-777"}`），没有用 next-auth 真实产生的值。

### 现状

- 库里所有通过 OAuth 建的账号，`google_id` / `github_id` 存的都是无意义的随机 UUID。真实的 ID 从来没有到过后端，库里没有，**所以无法只靠改数据库修复**，必须等修好的前端在用户下次登录时把真实 ID 带过来。
- 线上后端是 `v0.1.47`（2026-11-29 用 `/api/status` 核对，两个实例都在 2026-11-13 21:26 启动）。`v0.1.48` 已打 tag，还没有部署。`v0.1.47` 到 `v0.1.48` 没有改动登录相关的文件。

### 目标

1. 同一个 Google / GitHub 账号每次登录都进同一个本站账号。
2. 已有的 OAuth 账号不需要逐个人工修：本人下次登录时自动认回原账号（用户已确认采用这个做法）。
3. 前后端不论谁先上线、后端滚动升级到一半，都不会把真实 ID 错绑到新账号上。

不在本次范围内：合并已经产生的多余账号（由管理员在后台处理）；邮箱注册的账号与 OAuth 的关联（7 月的决策不变，见下）。

## 方案设计

### 请求格式

`POST /api/google/login`、`POST /api/github/login` 的请求体新增两个字段，原有字段不变：

| 字段 | 含义 | 来源 |
| --- | --- | --- |
| `id` | 不变，仍是 next-auth 的随机 `user.id` | `user.id` |
| `provider_account_id`（新） | provider 的账号 ID，后端认人只用它 | `account.providerAccountId` |
| `email_verified`（新） | provider 是否确认这个邮箱已验证，布尔值 | 谷歌取 ID token 的 `email_verified`；GitHub 用登录拿到的 access token 查 `GET /user/emails`，对应邮箱的 `verified` |
| `name`、`email`、`image` | 不变 | `user` |

**为什么新增字段，而不是直接把 `id` 换成真实 ID**：换 `id` 的话，新前端遇到旧后端时，旧后端会按真实 ID 查不到人、建一个新号并把真实 ID 绑在这个新号上。之后后端再升级，按真实 ID 能查到这个新号，认领逻辑永远不会触发，原账号只能人工修。线上的习惯是前端先发布（`v0.1.48` 就是前端先上线、后端至今未升级），这个顺序很容易出现。保留 `id` 的原值，旧后端（不认识新字段，gin 默认忽略未知字段）的行为就和现在完全一样，既不变好也不变坏；新后端只看新字段。每个请求由收到它的那个实例按自己的版本处理，后端滚动升级期间也不会错绑。

### 后端

改动在 `controller/oauth_login.go`（共用逻辑）、`controller/google.go`、`controller/github.go`、`model/user.go`。

**1. 取身份 ID。** 优先用 `provider_account_id`，没有时退回 `id`（兼容把真实 ID 放在 `id` 里的调用方，现有测试就是这样）。为空则拒绝，与现在相同。

**2. 拒绝 UUID 形状的 ID。** 谷歌的 `sub` 和 GitHub 的账号 ID 都是纯数字，不会是 `xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx`。收到这种值说明调用方把 next-auth 的 `user.id` 当成了账号 ID，返回 400 并记错误日志，不建号。这条让同样的问题以后只会明确地报错，不会再悄悄地每次登录建一个号。代价是新后端遇到旧前端时 OAuth 登录不可用，直到前端更新（见上线步骤）。

**3. 按真实 ID 查用户**，查到就登录，与现在相同。

**4. 查不到时尝试认领旧账号**（新增），在检查注册开关之前：

- 候选账号：邮箱与本次登录的邮箱相同（不分大小写），并且这个 provider 对应的 ID 列里存的是 UUID 形状的旧值。
- 没有候选：继续走原来的注册流程。
- 有候选但 `email_verified` 不是 `true`：拒绝登录，不认领，也不建号。不建号是因为一旦建了，真实 ID 就绑在新号上，原账号再也认不回来；GitHub 的邮箱验证查询偶尔失败时，用户重试即可。
- 候选多于一个：拒绝登录并记错误日志（正常数据里不会出现，出现说明需要人工处理）。
- 候选恰好一个且邮箱已验证：用带条件的更新把这一列从旧值换成真实 ID（`WHERE id = ? AND <列> = <旧值>`），在这个账号的日志里记一条系统日志，然后走与普通登录相同的 `loginExistingOAuthUser`。封禁和已删除的账号因此仍然登录不了，也不会因为认领失败而另建新号。
- 并发：两个请求同时认领同一个账号时，后到的更新影响 0 行，改为按真实 ID 重查并登录。

**5. 都不满足时注册新账号**，新账号的 ID 列写真实 ID。

认领只看 provider 自己的那一列：谷歌登录不会认领只绑过 GitHub 的账号，更不会碰没有绑过 OAuth 的邮箱注册账号。

### 前端（`ye4293/linkinfra-web`）

- 新增 `lib/oauth-login-payload.ts`：组装请求体（`id` 保持原值，加上 `provider_account_id` 和 `email_verified`），以及两个 provider 各自判断邮箱是否已验证的函数。
- `auth.config.ts` 的 GitHub 和谷歌两个分支改用它。
- 新增 `scripts/test-oauth-login.cjs`（`pnpm test:oauth-login`）：用项目里安装的 `@auth/core` 真实跑出两次登录的 `user` 和 `account`，断言请求体里的 `provider_account_id` 两次相同；另外覆盖邮箱验证的判断。

### 与 7 月决策的关系

`docs/plans/2026-07-30-oauth-provider-id-identity.md` 的决策是“OAuth 只认 provider id，不做 email 自动关联”，目的是关掉“邮箱相同就能登进别人账号”的接管面。本次在下面这些条件同时成立时按邮箱认领一次，其余情况仍然只认 provider id：

- 目标账号的 ID 列存的是 UUID 形状的旧值（说明它是这个 provider 的 OAuth 登录建的或登录过的，且真实 ID 从未记录）。
- provider 确认邮箱已验证。
- 同一 provider、同一邮箱下只有一个这样的账号。

认领之后这一列变成真实 ID，这个账号不再满足第一条，不会被再次认领。

剩余风险：邮箱在 provider 那边换了主人（例如企业邮箱重新分配、过期域名被别人注册），而原主人在修复上线后一直没有登录过，新主人会认领到原主人的账号。这是按邮箱关联固有的风险，只存在于还没有被认领的旧账号上。

## 影响范围

- **不涉及表结构变更**，没有数据迁移。认领会改写 `users.google_id` / `users.github_id` 的值（UUID 换成真实 ID），每次认领都有系统日志。
- **新后端 + 旧前端**：OAuth 登录被拒绝（400），直到前端更新。邮箱密码登录不受影响。
- **旧后端 + 新前端**：与现在完全相同（问题还在，但不会更糟）。
- 认不回来的情况，仍需管理员处理：
  - 原账号没有邮箱（例如邮箱超过 50 个字符没有落库）。
  - 用户在 provider 那边换了邮箱。
  - 用户这段时间实际在用的是后来多出来的某个账号（充值、建了 API key）。认领只会回到带邮箱的那个账号，通常是最早的那个。
- 这段时间多建出来的账号不会自动清理。
- 每次 GitHub 登录多一次对 `api.github.com/user/emails` 的请求。

### 排查受影响的账号（只读）

```sql
SELECT id, username, display_name, email, status, quota, used_quota, request_count,
       google_id, github_id
FROM users
WHERE google_id LIKE '________-____-____-____-____________'
   OR github_id LIKE '________-____-____-____-____________'
ORDER BY id;
```

带邮箱的行会在本人下次登录时自动认回；没有邮箱的行是多出来的账号或认不回来的账号。删除前确认余额、用量、请求数都是 0。

## 上线步骤

1. **先发布前端。** 新前端对旧后端没有任何行为变化，可以随时发布。
2. **再升级后端的全部实例**（`v0.1.49`，基于 `v0.1.48`，会连同 `v0.1.48` 的令牌来源路由一起上线；`v0.1.48` 的上线注意事项见 `docs/releases/v0.1.48-token-provider-routing.md`）。每个实例升级后立刻生效。
3. 让受影响的用户用谷歌登录一次，确认进的是原账号（`gg21`），后台该用户的 Google ID 变成一串数字。
4. 在后台删除多余的账号（`gg22`–`gg27`）。后台的删除是软删除（状态改为已删除、用户名改成 `deleted_…`），不要用 SQL 删。

如果顺序反了（后端先升级）：OAuth 登录会被拒绝，直到前端发布，不会产生错误数据。

回滚：后端回到旧版本后，已认领的账号（ID 列已是真实 ID）在旧后端上按随机 UUID 查不到，行为回到修复前；新前端可以保留。

## 验证方式

1. **先写失败的测试**：按线上前端的真实传参（每次登录 `id` 不同、邮箱相同）复现“每次登录建一个新号”，再改代码。
2. 后端测试覆盖：按 `provider_account_id` 认人；拒绝 UUID 形状的 ID；认领的每一个条件（邮箱未验证、非旧值、跨 provider、多个候选、封禁、已删除、注册关闭、大小写）；认领不重复发放注册赠额和邀请奖励；并发认领。
3. 变异检查：逐个去掉上面的行为，对应测试应当失败。
4. `go build ./... && go vet ./... && go test ./...`。
5. 本地联调：在仓库外用全新的临时 SQLite 库起后端（`NODE_TYPE=master`），按截图里的数据（一个带邮箱的旧账号加几个没有邮箱的多余账号）用 curl 发新旧两种请求体，核对登录到的账号和库里的值。
6. 前端：`pnpm test:oauth-login`、类型检查、`next build`；用旧后端（`v0.1.47` 的代码）接收新请求体，确认行为不变。
7. 无法在本地验证的：真实的谷歌 / GitHub 登录全流程（需要线上的 OAuth 凭据和回调地址）。上线后用受影响的账号实际登录一次确认。
