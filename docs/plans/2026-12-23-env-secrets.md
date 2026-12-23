# 敏感信息迁移到环境变量

## 1. 背景与目标

按《LinkInfra 前后端部署与环境变量》要求，把写死在代码与脚本里的敏感信息改为从环境变量读取：

- `common/config/config.go` 中写死的 S3/R2 凭据（`CfFileAccessKey`、`CfFileSecretKey`、`CfFileEndpoint`，以及注释掉的旧 Cloudflare R2 凭据）。
- `test_cache.py`、`test_mid_conv_system.py` 写死的 API Key。
- `controller/option.go` 的 `GetOptions` 只过滤 `Token` / `Secret` / `ApiKey` 后缀，`CfFileAccessKey`、`CfImageAccessKey` 以明文返回。

说明：远端 `bd1f3477`（v0.1.62）已包含 MFA、`MFA_ENCRYPTION_KEY`、`INITIAL_ROOT_PASSWORD` 和 `GetOptions` 过滤 |Key 后缀（白名单 `TurnstileSiteKey`、`StripePublicKey`）。本计划中 `controller/option.go`、`model/main.go` 的本地改动与远端重复，合并时已丢弃，采用远端实现。剩余真正新增的是存储凭据迁移到 `CF_FILE_*` / `CF_IMAGE_*` 环境变量、`model/option.go` 环境变量优先、测试脚本去明文以及对应的回归测试。前端仓库 `~/Desktop/linkinfra-web` 在本机不存在，前端侧未改动。

## 2. 方案设计

- `common/config/config.go`：`CfFile*` / `CfImage*` 改为 `env.String("CF_FILE_ACCESS_KEY", "")` 等。
- `model/option.go`：数据库加载同名 option 时，环境变量非空则优先，避免旧库明文覆盖部署环境。
- e2e 脚本：由 harness 传入 `INITIAL_ROOT_PASSWORD`，`login_root()` 兼容旧版本二进制。
- 测试脚本：改为读取 `EZLINK_API_KEY` 环境变量。

## 3. 影响范围

- 部署必须配置 `CF_FILE_*`（或保留数据库 option），否则文件上传功能会失效；首次启动的 `INITIAL_ROOT_PASSWORD` 已由远端 v0.1.62 强制要求。
- 已经泄露的旧 S3 凭据与 API Key（历史提交中可见）需要到提供方轮换。

## 4. 验证方式

- `go build ./... && go vet ./... && go test ./...`。
- `model/env_secrets_test.go`、`model/option_env_test.go`、`controller/option_filter_test.go` 覆盖存储凭据不再写死、环境变量优先与 option 脱敏。
