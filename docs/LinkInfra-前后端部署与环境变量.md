# LinkInfra 前后端部署与环境变量

适用于现有 AWS 多节点后端、Docker Compose、外部 PostgreSQL 和 Redis，以及独立部署的 `linkinfra-web` 前端。包含 2026-12-23 的 MFA 和个人访问令牌分权限发布说明。后端沿用现有 AWS 分发流程，前端以 Vercel 为例。

**从 v0.1.62 至 v0.1.64 升级到 v0.1.65，MFA 功能无需新增环境变量，也无需修改 Compose。** 继续使用原来的 `MFA_ENCRYPTION_KEY` 或持久化密钥文件。所有节点共用同一份密钥，已有验证器无需重新绑定。若跨过存储配置版本，请另行核对 [v0.1.63 和 v0.1.64 的存储变更](CHANGELOG.md)。

仅做本次功能升级时，可直接从第 3 节核对发布版本。首次部署、尚未完成安全加固或正在处置凭据泄露时，按第 1、2 节核对密钥。其中只有 `OAUTH_LOGIN_SECRET` 在两端共用。

| 操作 | 未开启 MFA | 已开启 MFA |
| --- | --- | --- |
| 密码、GitHub 或 Google 登录 | 正常登录 | 通过主凭据后，5 分钟内输入动态码或一次性备用码 |
| 访问控制台、查看个人访问令牌、日常管理 | 按账号权限访问 | 按账号权限访问 |
| 创建个人访问令牌或修改权限 | 确认当前密码。纯第三方账号需在登录后 5 分钟内操作 | 需要当前会话的操作授权，登录验证不代替操作授权 |
| 邮箱找回密码 | 符合条件的账号提交邮件码和新密码 | 还需提交验证器动态码 |

用户在头像菜单的「安全设置」中自行开启或关闭 MFA。关闭或换机后，原有登录会话失效。此前已经签发的个人访问令牌、模型 API 密钥需单独管理。

**升级到 v0.1.66 分权限令牌版本**　无需新增环境变量。先让一个 Master 执行既有的 AutoMigrate，在 `personal_access_tokens` 增加 `scopes`、`expires_at`、`last_used_at`、`last_used_ip`，原记录保留个人只读权限。全部后端节点升级后再发布前端并开放签发、改权。新令牌与已改权的旧令牌在旧节点上均无法认证，未改权的旧令牌保持个人只读。回退前暂停签发和改权，并通知依赖分权限令牌的集成方。保留新增列。详见[授权模板和验收](plans/2026-12-23-scoped-personal-access-tokens.md)。

**发布顺序**　隔离和备份 → 确认 MFA 密钥 → 准备两端配置与发布版本 → 更新一个 Master → 验证并更新副本 → 发布前端 → 管理员绑定或验证 → 恢复访问。若是正在发生的安全事件，先执行第 3 节的隔离措施。

## 1. 首次部署或事故处置时核对密钥

| 变量 | 后端所有节点 | 前端生产环境 | 首次配置或轮换 |
| --- | --- | --- | --- |
| `SESSION_SECRET` | 更新 | 不配置 | 轮换后端登录会话密钥，所有节点使用同一个值 |
| `OAUTH_LOGIN_SECRET` | 更新 | 更新或补齐 | 生成一次，两端服务端逐字一致，供 GitHub 和 Google 登录使用 |
| `MFA_ENCRYPTION_KEY` | 新增或沿用 | 不配置 | 加密用户验证器密钥，按第 2 节确定值，长期保存 |
| `AUTH_SECRET` 或 `NEXTAUTH_SECRET` | 不配置 | 更新 | 轮换前端会话密钥。已有 `NEXTAUTH_SECRET` 可以继续用该名称。两者同时存在时 `AUTH_SECRET` 优先，清理冲突旧值 |

如果已使用先前生成的 `backend-changes.env` 和 `frontend-changes.env`，这两个文件只覆盖会话及 OAuth 密钥，**还缺后端的 `MFA_ENCRYPTION_KEY`**。按变量名合并到现有配置，不要用增量文件覆盖完整的 `.env`。如已完成本次轮换且密钥未再次暴露，沿用已准备好的新值。

### 其他变量如何处理

| 位置 | 变量 | 操作 |
| --- | --- | --- |
| 后端 | `SQL_DSN`、`REDIS_CONN_STRING` | 沿用原数据库和缓存实例。若凭据可能泄露，在提供方轮换，更新所有使用方并撤销旧凭据 |
| 后端 | `ALLOWED_ORIGINS`、`FRONTEND_BASE_URL` | 原配置均为 `https://platform.linkinfra.ai`，域名没变就保留。前者控制跨域，后者为现有部署兼容项 |
| 后端 | `NODE_TYPE` | 只保留一个 `master` 负责迁移。其他节点沿用副本角色，例如 `slave` |
| 后端 | `INITIAL_ROOT_PASSWORD` | 升级已有库时不设置。仅确认全新空库后首次启动使用 14–20 位独立随机密码，初始化后移除 |
| 后端 | `TRUSTED_PROXIES` | 留空沿用现有 ALB 私网代理默认范围。建议只填已核实的代理 IP 或 CIDR，逗号分隔。无反代填 `none` |
| 后端 | `UPSTREAM_ALLOWED_IPS` | 默认留空。若原先使用 `ALLOW_PRIVATE_UPSTREAM=true`，请改为逐个填写获批上游或渠道代理的 IP，逗号分隔，并在网络层限制端口 |
| 后端 | `CALLBACK_SECRET` | 使用可灵回调时核对。已有独立密钥就沿用，未单独配置时回调签名依赖 `SESSION_SECRET`。轮换前核对在途任务，切换后复查未完成回调 |
| 前端 | `AUTH_URL` 或 `NEXTAUTH_URL` | 控制台地址为 `https://platform.linkinfra.ai`。优先读取 `AUTH_URL`，避免两个值冲突 |
| 前端 | `NEXT_PUBLIC_API_BASE_URL` | 保留已验证的后端 HTTPS 地址，末尾不加斜杠、`/api` 或 `/v1`。不要填控制台域名。若正式后端为 `https://api.linkinfra.ai`，就填该地址 |
| 前端服务端 | `GITHUB_ID`、`GITHUB_SECRET`、`GOOGLE_ID`、`GOOGLE_SECRET` | 使用环境变量作为 OAuth 备用配置时核对这些值。若存在泄露风险，轮换提供方密钥并同步后端系统设置和前端备用配置 |

### 可选的渠道出站代理

先更新所有后端节点和控制台，再在「渠道管理 → 新建或编辑渠道 → 基本配置 → 渠道代理」中填写地址。上游地址仍填服务商的 API 地址。支持 `http`、`https`、`socks5` 和 `socks5h`，例如 `https://proxy.example.com:8443` 或 `socks5://user:pass@proxy.example.com:1080`。用户名和密码里的特殊字符需做 URL 编码。地址不要带路径、查询参数或片段。清空后保存即可恢复直连。

- 点「Fetch model list」可用当前输入的代理试拉模型。编辑时仍使用已保存的上游和可用密钥。保存后再执行渠道测试。代理失败时该渠道不会回退到直连，若触发跨渠道重试，则按下一渠道的配置发出请求。
- 后端把地址保存在渠道 `config` 的 `proxy` 字段，无需迁移。代理凭据随配置保存，管理员查看详情时能读取。启用内存缓存时，修改代理会刷新当前节点，其他节点按现有同步间隔生效。
- 私有代理须填写明确的 IP，并在各后端的 `UPSTREAM_ALLOWED_IPS` 中放行。该设置也放行同一 IP 的其他出站端口，建议用防火墙限制端口。网关会核验代理和上游地址，代理端可能重新解析上游域名，因此仅使用可信代理，并在代理端设置相同的内网和元数据访问限制。代理配置不用于用户提供的素材下载和回调。

## 2. 选择 MFA 密钥并准备配置

按实际情况只选一行。**只要数据库登记过密钥指纹，即使暂时没有用户绑定，也不能直接换一把新密钥。**

| 当前情况 | 该怎么做 |
| --- | --- |
| 已通过环境变量启用 MFA | 从受信任的配置源取得现有 `MFA_ENCRYPTION_KEY`，所有节点继续使用 |
| 原来使用文件 | 先备份正常节点的 `./data/.linkinfra/mfa.key`。通过受保护的密钥管理渠道将文件里的 Base64 文本原样导入变量，去掉末尾换行，不要二次编码 |
| 确认从未初始化 MFA | 生成一次独立的 32 字节随机密钥，用标准 Base64 编码并保存。所有节点共用这一个值 |
| 不确定是否初始化、找不到原值或节点之间不一致 | 暂停切换。从正常实例、原配置或备份核实密钥。仅凭某台机器上没有文件，无法判断数据库是否已初始化 |

需要新生成密钥时，在可信终端内每份独立运行一次下列命令。只在首次初始化时为 MFA 运行一次。不要把命令写进实例启动脚本。

```bash
openssl rand -base64 32
```

将值保存在受控的密钥管理系统中，限制读取权限。单独备份 MFA 密钥，与数据库备份分开保管。不要把密钥写入 Git、镜像、工单或日志。可参考 [AWS 密钥管理建议](https://docs.aws.amazon.com/secretsmanager/latest/userguide/best-practices.html)。

### 配置填写示例

以下只展示本次变动的字段。尖括号是占位符，不能原样上线。每个变量在对应配置内只保留一行。

**后端 `.env` 增量**

```dotenv
SESSION_SECRET=<本次后端会话密钥>
OAUTH_LOGIN_SECRET=<本次两端共享的OAuth密钥>
MFA_ENCRYPTION_KEY=<第2节确定的长期MFA密钥>
```

**前端 Production 增量**

```dotenv
AUTH_SECRET=<本次前端会话密钥>
OAUTH_LOGIN_SECRET=<本次两端共享的OAuth密钥>
```

配置 `MFA_ENCRYPTION_KEY` 后，后端不会再读写 `mfa.key`。显式空值、格式错误、复用后端会话或 OAuth 密钥、密钥不匹配都会阻止启动。若仍选择文件模式，**整行省略该变量**，并保证所有节点使用同一份持久化文件。用户仍可自行绑定和换机。

## 3. 发布前准备

1. **先隔离并备份。** 若正在处置入侵，先限制控制台和后端管理入口，只允许可信运维访问，保留前端服务到后端的必要访问。保存数据库快照、现有配置、原 MFA 密钥、审计记录和网关日志。记录当前和目标后端镜像摘要、前端部署版本。
2. **确认发布物。** 两个仓库均需包含本次改动和新增文件。后端应包含 `model/mfa_key.go` 的环境变量读取和 MFA 路由，前端应包含 `/dashboard/security` 页面及 MFA 代理接口。合并远端更新后重新构建并验证，登记实际版本。后端仓库的 [Docker 镜像工作流](../.github/workflows/docker-image-amd64.yml) 可由版本标签或手动触发。不要仅凭 `latest` 判断修复已发布。
3. **核对前端依赖。** 编写时前端锁文件仍为 Next.js 14.2.28。该系列已退出支持。发布前核实并处理框架安全更新，完成回归。见 [Next.js 安全公告](https://nextjs.org/blog/security-update-2025-12-11) 和 [支持范围](https://nextjs.org/support-policy)。
4. **核对节点配置。** 现有 Compose 使用 `env_file` 加载 `.env`，无需把新密钥再写进 YAML。附件将 `NODE_TYPE=master` 写在 `environment` 中，它会覆盖 `.env` 同名值。若所有节点使用同一模板，应先让 AWS 按节点角色设置该项，避免每台都成为主节点。见 [Compose 环境变量优先级](https://docs.docker.com/compose/how-tos/environment-variables/envvars-precedence/)。
5. **预先准备两端新配置。** 确认 HTTPS 正常，节点时间同步，新旧版本不会同时接收管理流量。前后端共享密钥需要在同一维护窗口切换。若 Vercel 生产分支会自动上线，在合并前安排[手动切换生产域名](https://vercel.com/docs/deployments/promoting-a-deployment)，避免新版前端先于后端接管流量。

## 4. 先更新 AWS 后端

1. 将第 2 节的后端配置纳入 AWS 现有分发流程，并更新以后新增实例使用的配置。继续使用原 `./data:/data` 和 `./logs:/app/logs` 挂载。
2. 在实际部署目录执行配置检查。以下命令只验证 Compose 能否解析，不能验证密钥是否匹配数据库。避免运行会显示完整配置和凭据的命令。见 [Compose 配置检查](https://docs.docker.com/reference/cli/docker/compose/config/)。

   ```bash
   docker compose --env-file .env -f docker-compose.deploy.yml config --quiet
   ```

3. 通过原流程先更新唯一的 Master。确保使用新镜像和新环境变量重新创建容器。单独执行 [docker compose restart](https://docs.docker.com/reference/cli/docker/compose/restart/) 不会加载变更后的变量。
4. 等待主节点自动迁移 `account_securities`、`mfa_key_identities`。本版为 `account_securities` 新增 `login_digest`、`login_expires_at` 两列。确认没有 `MFA initialization failed` 或数据库错误。完成下方检查，再逐批更新其余副本。每台通过后才加入流量池。

### 每台后端的只读检查

适用于你提供的 `linkinfra` 容器、宿主机端口 `5001` 和上述三项后端变量均已配置的场景。在每台宿主机运行。若实际容器名不同，以部署机为准。检查不会输出密钥。

```bash
(
  set -euo pipefail
  docker inspect --format '{{.Config.Image}} {{.Image}}' linkinfra
  docker exec linkinfra sh -ec '
    test -n "$SESSION_SECRET"
    test -n "$OAUTH_LOGIN_SECRET"
    test -n "$MFA_ENCRYPTION_KEY"
  '
  base='http://127.0.0.1:5001'
  curl -q --noproxy '*' -fsS --max-time 10 "$base/api/status" |
    python3 -c 'import sys, json
data = json.load(sys.stdin)
if data.get("success") is not True:
    sys.exit("status check failed")
print("API OK", data.get("data", {}).get("version", ""))'
  code=$(curl -q --noproxy '*' -sS --max-time 10 -o /dev/null -w '%{http_code}' "$base/api/user/mfa/status")
  echo "Unauthenticated MFA status = $code"
  test "$code" = 401
  echo "Node checks passed"
)
```

核对镜像与发布记录。应看到 `API OK`、匿名请求返回 `401` 和 `Node checks passed`。若返回 `404`，先检查镜像和路由。此检查只确认节点基本可用，动态码和跨节点授权还需按第 6 节验证。

## 5. 再发布前端

1. 在 Vercel 现有 `linkinfra-web` 项目进入 **Settings → Environment Variables**，选择 **Production**。若使用其他平台，在对应生产项目设置相同变量。
2. 按需核对第 2 节的前端两项，核对控制台和 API 域名。前端无需配置 `SESSION_SECRET`、`MFA_ENCRYPTION_KEY`、数据库或 Redis 凭据。任何密钥都不能加 `NEXT_PUBLIC_` 前缀。公开变量会在构建时写入客户端代码，详见 [Next.js 环境变量说明](https://nextjs.org/docs/14/app/building-your-application/configuring/environment-variables)。
3. 选择包含安全设置页面的目标提交，发起新的生产构建。仅修改环境变量不会更新旧部署。确认生产域名指向新版本，管理入口仍暂时限制访问。见 [Vercel 环境变量更新](https://vercel.com/docs/environment-variables/managing-environment-variables)。
4. 如启用 GitHub 或 Google 登录，核对提供方回调地址为 `https://platform.linkinfra.ai/api/auth/callback/github` 或 `https://platform.linkinfra.ai/api/auth/callback/google`，分别完成一次登录验证。

## 6. 验收后恢复访问

- [ ] **核对登录状态。** 本次升级本身不会撤销已有登录。事故处置时需轮换两端会话密钥并撤销受影响的管理令牌，验证旧凭据已失效。
- [ ] **先保护管理员。** 在可信网络登录 Root 和其他管理员，进入右上角头像 → 安全设置，或访问 `/dashboard/security`。首次绑定时验证密码、扫码、输入六位动态码，离线保存只展示一次的 4 个备用码。已有绑定直接验证原设备。如发现陌生绑定，暂停开放并核查。
- [ ] **按操作验证。** 用两个浏览器登录已开启 MFA 的测试账号。完成登录后访问管理页和令牌列表，不出现整页验证。点击「创建令牌」时再输入新的动态码。缺少操作授权时后端返回 `403` 和 `mfa_required`。操作授权在本会话内可复用 5 分钟，不能跨浏览器使用。
- [ ] **验证自主开关。** 未绑定账号无需先绑定即可使用控制台。用测试账号确认关闭 MFA 会退出全部设备，再次登录无需动态码。
- [ ] **多节点一致。** 在负载均衡后确认同一会话切换到另一节点仍有效。用测试账号在不同节点分别验证，每次等待新的动态码，避免重复使用同一码。
- [ ] **业务可用。** 验证密码登录、已启用的第三方登录、正常模型请求及必要上游。检查异常登录、令牌和渠道变更记录。
- [ ] **处置泄露凭据。** 若本次为事故处置，修改受影响账号密码，逐项核查并撤销已泄露的管理令牌、个人访问令牌、模型 API Key 和第三方凭据。会话密钥轮换不能代替这些操作。确认所有旧实例退出流量池且未发现持续异常，再恢复对外访问。参阅 [OWASP 密钥管理指南](https://cheatsheetseries.owasp.org/cheatsheets/Secrets_Management_Cheat_Sheet.html)。

## 7. 异常处理和回退

| 现象 | 优先处理 |
| --- | --- |
| `MFA initialization failed` | 检查变量是否为空、是否为标准 Base64 编码的 32 字节、是否误用其他密钥。指纹不符时恢复原值，不要删除指纹或覆盖旧文件 |
| 升级已有环境却提示 `INITIAL_ROOT_PASSWORD` | 立即停止切换，核对 `SQL_DSN` 是否指向正确的生产库。不要用初始化密码绕过检查 |
| 登录后反复掉线，或部分请求反复要求 MFA | 核对所有节点的镜像、认证密钥版本、时钟和共享数据库。检查前端生产域名、HTTPS 和 Cookie。只比对配置版本，不打印值 |
| GitHub 或 Google 登录失败 | 核对两端 `OAUTH_LOGIN_SECRET`、生产构建、API 地址、回调域名与提供方配置 |
| 原私有上游不可用 | 检查出站地址限制。仅对已审批的 IP 单独放行，不要开放整个内网 |

**发布失败时停止继续分发，摘除异常节点，保持管理入口隔离。** 优先修正配置。需要回退时选用与当前数据库和 MFA 机制兼容、已验证安全的一对前后端版本，保留正确的 MFA 密钥和已轮换的凭据。若回退到仅支持文件的版本，先在每台宿主机恢复同一密钥至 `./data/.linkinfra/mfa.key`，目录权限 `0700`、文件权限 `0600`，确认服务账号可读。不要恢复已泄露的密钥、清空安全表或让旧漏洞版本重新对公网提供服务。重新完成节点检查和登录验收后再开放。

更多账号恢复、换机和审计说明见[自主 MFA 上线与应急检查](security-hardening-rollout.md)。
