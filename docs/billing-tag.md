# 渠道计费标签

渠道编辑页新增可选的 Billing tag（计费标签），例如 `vertex-gemini`、`vertex-claude`。标签把若干渠道归成一组，用来给用户按组设置折扣、按组统计消耗。

标签只管计费和统计，不参与选渠、失败重试和 Responses 状态绑定；这些仍由 Provider 决定，见 `docs/channel-provider.md`。打了标签的渠道照常与其他渠道互相重试。

## 配置

渠道：保存在渠道现有 `config` JSON 的 `billing_tag`，无需数据库迁移。

```json
{"billing_tag":"vertex-claude","region":"global"}
```

- 只允许英文字母、数字、`.`、`_`、`-`，最长 64。匹配时忽略大小写和首尾空格，前端保存时统一转为小写。
- 含其他字符（包括中文等非 ASCII 字符）、超长或不是字符串的标签在保存渠道时被拒绝。
- 标签只看 `config` 里的 `billing_tag` 这一项：`config` 的其他字段写错（例如区域映射不是合法 JSON）不影响标签生效。
- 多个渠道可以用同一个标签，渠道类型不必相同。
- 清除标签：在渠道编辑页清空 Billing Tag 后保存。直接调用 `PUT /api/channel/` 时，`config` 传空字符串不会生效（空值在更新时被跳过，原 `config` 保持不变）；要清除请传去掉 `billing_tag` 后的 `config`，没有其他配置项时传 `"{}"`。

用户：编辑用户 → Billing Tag discounts。编辑页列出渠道上现有的标签，留空时使用倍率 `1.0`。用户配过、但已没有渠道使用的标签会标为 `Not used by any channel`。这类折扣会在渠道重新使用该标签时生效，也可以从表单移除。子用户继承主用户的配置。

管理员通过 `GET /api/user/:id` 读取 `billing_tag_discounts`，通过 `PUT /api/user/` 更新：

```json
{"id":123,"billing_tag_discounts":{"vertex-gemini":0.7,"vertex-claude":0.85}}
```

标签名需使用规范写法（小写且无首尾空格），折扣需为大于 0 的数字。省略此字段或传 `null` 时保留已有配置，传 `{}` 时清空配置。

## 折扣取值

请求按选中渠道的 `config.billing_tag` 查用户的标签折扣。未设置标签或用户未配置该标签时，取 `1.0`。

`组合倍率 = 等级折扣 × 渠道折扣 × 用户的计费标签折扣 × 模型折扣`

失败重试换了渠道后，折扣按最终成功的渠道重新取值。要让某个用户无论走哪条渠道都是同一折扣，给这些渠道打同一个标签。

## 适用范围

标签折扣的适用范围如下。

- 生效：文本对话（OpenAI 兼容接口、Claude Messages、Gemini 原生、Responses）、System One、图片生成与编辑（`/v1/images/generations`、`/v1/images/edits`）、音频（`/v1/audio/*`）、Flux 原生接口（`/flux/v1/*`）。
- 不生效：视频类接口、异步图片接口 `POST /v1/async/images/generations`、Recraft 图片接口、OCR，以及 xAI 内容违规的固定扣费。

## 日志

- 文本对话、Claude Messages、Gemini 原生、Responses 和 System One 的消费日志带计费明细。命中折扣时，明细记录 `billing_tag` 和 `billing_tag_discount`，管理员可以查看标签名和倍率。
- 只有折扣确实来自标签才会记录：渠道打了标签、但用户没有配置该标签的折扣时，日志不带 `billing_tag`。
- 图片、音频和 Flux 的消费日志本来就没有计费明细，标签折扣已经体现在扣费额里，但日志里看不到命中的标签。

标签是管理端的内部分组名：用户查询自己的日志（`/api/log/self`）和资料（`/api/user/self`）时不返回标签名。

## 统计

管理员总览页的 Usage by source 按来源列出最近 24 小时的消耗（`/api/dashboard/stats` 的 `source_stats`）：

- 打了标签的渠道按标签归组，同一标签下不同类型的渠道合并。
- 没有标签的渠道按渠道类型归组。
- 渠道已删除的消耗合并为一项。

统计按日志的 `channel_id` 聚合后再归组，覆盖文本、图片、视频、音频全部消费日志。几点口径：

- 归组依据是渠道当前的配置：给渠道改标签后，窗口内已有的消耗会跟着算到新的组。
- 渠道打了标签，它的消耗就算在该标签下，与用户有没有配置该标签的折扣无关。所以这里的金额不能用日志里的 `billing_tag` 字段对账，要按日志的 `channel_id` 对。
- 与同页的小时、模型、用户统计口径一致，包含渠道测试写入的消费日志。
- 来源统计的查询出错时，总览的其他数据照常返回，只是这一次没有来源列表。这样的结果不进缓存（返回的 `cached_until` 等于 `end_timestamp`），下一次请求会重新查询。

## 接口

`GET /api/channel/billing_tags`（管理员）返回所有渠道上配置的标签及渠道数（含已禁用的渠道），按标签名排序：

```json
{"success":true,"message":"","data":[{"tag":"vertex-claude","channel_count":2}]}
```

## 上线注意

- 前后端需要配套发布。用户折扣的管理接口使用 `billing_tag_discounts`。
- 已有标签折扣继续从原存储列读取，无需数据库结构迁移。旧的按渠道类型配置在新版本中停止生效。仍需保留的类型折扣，请按业务分组为渠道配置标签并给用户配置对应折扣。跨类型共用一个标签时，同一用户在该标签下使用同一个倍率。
- 多实例滚动发布期间，旧版本实例仍可能使用渠道类型折扣。完成实例升级后再更新用户的标签配置。新版本使用 `billing_tag_discounts:v1:<用户 id>` 缓存用户折扣。
- 修改渠道的标签后，新请求按新标签计费。开启渠道内存缓存时，如果重试没有可用的其他渠道而回退到上一个渠道，该路径可能在下一次渠道缓存同步前继续使用旧标签。
