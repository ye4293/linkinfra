# Vercel AI Gateway 渠道

## 背景与目标

新增独立的 Vercel 渠道类型。管理员选择 Vercel 后，使用 Vercel AI Gateway API Key 和默认网关地址即可配置 Claude 渠道。客户端可以继续使用现有 Claude 模型名，渠道将模型名转换为 Vercel 接受的完整 ID。

## 方案设计

- 在现有类型末尾追加 Vercel（51），注册默认地址 `https://ai-gateway.vercel.sh`、渠道选项和供应商显示名称。管理端表单使用后端的类型和默认模型接口，并为 Vercel 显示默认地址和 Token 计数设置。
- Anthropic 原生请求复用现有 Messages 转发和流式响应处理。上游使用渠道实际选中的 API Key 设置 `x-api-key`，发送 `anthropic-version` 并沿用现有 beta 过滤设置。OpenAI Chat Completions 入口沿用现有 OpenAI 到 Anthropic 的转换和响应处理。
- 模型转换仅在 Vercel 上游请求生效。先应用现有的渠道模型映射，再转换已知 Claude 别名，例如 `claude-sonnet-4-6` 到 `anthropic/claude-sonnet-4.6`，`claude-haiku-4-5-20251001` 到 `anthropic/claude-haiku-4.5`。对带点号的 Claude 短名补齐 `anthropic/`，接受完整 ID，避免重复添加前缀。日期别名使用明确对应关系，避免猜测版本。自动补全发生在转发层，保留现有渠道选择和计费依据。
- 后台模型拉取走 `GET /v1/models`，显示 Vercel 目录中的 Claude 模型。渠道预置提供常用 Claude 对外名称。开启 Token 计数后，`POST /v1/messages/count_tokens` 复用同一套模型转换并使用渠道 Key。生成、计数及模型拉取都兼容根地址和尾部带 `/v1` 的 Base URL。

## 影响范围

涉及 linkinfra 的渠道注册、Claude 转发、计数与模型发现，以及 linkinfra-web 的渠道表单。无需数据库迁移，已有渠道编号和行为保持原样。本次范围为通过 Vercel 调用 Claude。

## 验证方式

- 通过生产适配器和本地 HTTP 上游验证路径、查询参数、所选渠道 Key、Claude 版本头、原始扩展字段及流式/非流式请求。
- 覆盖常用别名、带日期的别名、完整 ID、显式映射、重试换渠道、Token 计数和模型列表解析。
- 核对调用方模型和扣费行为，运行相关 Go 测试及 `go build ./...`、`go vet ./...`。对前端运行类型检查。候选模型 ID 用 Vercel 的公开目录核对，真实推理验证需要可用的 Vercel Key。

## 实际验证

- 后端编译、静态分析和全量测试通过。流式和非流式用例都检查了调用方模型名、上游完整 ID、消费日志和实际扣费。
- 前端 TypeScript 类型检查通过。界面从后端渠道选项获取 Vercel 类型和默认 Base URL，支持开启 Token 计数及配置 Beta 过滤。
- 模型拉取返回 Vercel 的完整 Claude ID，保留实时 `fast` 型号，过滤 `batch` 和其他厂商模型。巡检以实际发送的 ID 判断已配置的别名，避免将可用别名误判为已删除。
- 使用真实 Vercel API Key 通过本地 linkinfra 二进制联调。模型拉取返回 19 个实时 Claude ID。Haiku 4.5 的短名、完整 ID 和显式别名分别通过原生 Messages、SSE、Token 计数和 OpenAI Chat Completions 验证。SSE 收到 `message_stop`，计数返回 12，三条推理消费日志均记录调用方模型名并完成扣费。
