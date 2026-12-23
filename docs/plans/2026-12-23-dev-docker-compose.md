# 本地开发环境 Compose 文件

## 1. 背景与目标

线上使用 `docker-compose.yml`（`env_file: .env` + AWS 多节点部署，镜像来自 CI）。本地开发缺少一个不依赖外部 PostgreSQL / Redis、直接构建当前代码的启动方式。

## 2. 方案设计

- 新增 `docker-compose.dev.yml`（不影响受跟踪的 `docker-compose.yml` 和 `docker-compose.deploy.yml`）：
  - `build.context: .` 使用当前仓库 Dockerfile 构建本地镜像 `linkinfra-dev:local`
  - SQLite 数据库文件 `./data/dev.db`（挂载 `./data:/data`）
  - 显式空 `SQL_DSN`、`REDIS_CONN_STRING`（无外部依赖）
  - 开发用固定 `SESSION_SECRET` / `OAUTH_LOGIN_SECRET`，并设置 `INITIAL_ROOT_PASSWORD` 默认值
  - `NODE_TYPE=master` 负责建表迁移；文件模式 MFA 密钥生成在 `./data/.linkinfra/mfa.key`

## 3. 影响范围

- 仅新增本地开发文件，不修改线上 compose 与环境变量。
- `data/`、`logs/`、`.env*` 都在 `.gitignore` 中，开发产生的库和日志不会入库。

## 4. 验证方式

- `docker compose -f docker-compose.dev.yml config --quiet` 校验语法。
- 构建并启动后访问 `http://localhost:3000/api/status` 返回 `success: true`。
