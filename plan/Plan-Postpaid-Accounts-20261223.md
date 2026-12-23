# SurData 网关后付费账户与月结对账实施计划

- **日期**：2026-12-23
- **涉及仓库**：
  - `new-api-surdata`（`/home/alex/SurData/new-api-surdata`）：后付费账户模型、授信计费引擎、账单生成与核销、管理台与对账接口
  - `SurVideo`（`D:\Documents\Program\SurData\SurVideo`）：异步视频任务完工计费事件回调与补偿查询接口
- **状态**：待评审（未修改产品代码）

---

## 1. 背景与要解决的问题

当前 SurData 正在对接多家 B2B 算力聚合/Token 网关平台（如字字动画、百度词元所等），这类平台普遍采用**先调用、按月/按期对账结单、只统计成功任务**的商务模式，而现有网关存在三个核心缺口：

1. **NewAPI 原生仅支持预付费钱包与订阅包**：
   - `NewBillingSession` 强依赖 `users.quota > 0` 与余额原子预扣，余额不足直接返回 `403`。
   - 对接月结平台时，若手动预充虚高余额，既无法区分“实收预付款”和“赊账授信额度”，又容易因估算偏差导致中途误报余额不足/401，触发对方平台自动停用渠道（如字字动画明确规定“上游 401 / 余额不足会被自动停用”）。
2. **`SurVideo` 桥接路由存在记账与留存断层**：
   - 字字动画 `/v8/videos/generations` 和方舟 Seedance `/api/v3/contents/generations/tasks` 当前经 `router/survideo-router.go` 鉴权后直接反代至 `SurVideo`，**不经过 NewAPI 计费与日志落库**。
   - `SurVideo` 本地持久化库（`survideo.db`）的 `taskStore.sweep` 默认 **7 天自动清理任务记录**（Draft 为 14 天），无法支撑跨月对账和审计留痕。
3. **缺少合同价与对账核销闭环**：
   - 平台合作常按人民币精确计价（如 `0.06 元/秒`），直接复用 NewAPI 美元倍率与汇率容易产生换算误差；同时缺少冻结账期、导出对账明细、登记银行回款核销的完整账务闭环。

---

## 2. 设计目标与原则

1. **零侵入存量预付费用户**：所有存量用户默认保持 `billing_mode = "prepaid"`，现有充值、预扣、订阅与日志行为 100% 保持不变。
2. **全协议统一记账，仅成功任务入账**：覆盖 NewAPI 标准路由（文本、图片、音频、`/v1/videos` 等）与 `SurVideo` 桥接路由（`/v8/videos/generations`、`/api/v3/contents/generations/tasks`）；失败、取消、超时任务不产生应收。
3. **双层风控（软预警 + 可选硬熔断）**：
   - 针对对上游 401/402 高度敏感的 B2B 平台（如字字动画），支持“软预警”模式——达到阈值立即告警管理员但不中断线上调用；
   - 针对普通月结客户，支持“硬熔断”模式——达到授信上限自动拒单，严控坏账敞口。
4. **账务事实永久留存且严格幂等**：以独立明细表 `postpaid_usage_items` 作为对账唯一事实源，与 `SurVideo` 7 天媒体/任务清理完全解耦；任务 ID 唯一约束防止重复记账。
5. **精确货币计价，避免浮点误差**：账单与明细金额使用整数最小单位（如 `0.0001` 元，即 1/100 分，支持最多 4 位小数单价，与字字动画等平台精度对齐）。
6. **兼容双实例共享 SQLite 部署**：GPU 宿主机当前 `13000`（主）与 `13008`（从，`NODE_TYPE=slave`）共享 `one-api.db`，表迁移、内部计费回调及补偿任务仅在主节点执行，避免双节点写锁冲突。

---

## 3. 数据模型设计（`new-api-surdata`）

### 3.1 `users` 表扩展字段（GORM `AutoMigrate`，均带安全默认值）

| 字段 | 类型 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `billing_mode` | `varchar(16)` | `'prepaid'` | 计费模式：`prepaid`（预付费）\| `postpaid`（后付费） |
| `credit_limit` | `bigint` | `0` | 授信上限（单位：对应币种最小金额单位 `1e-4`；`0` 表示禁止透支，`-1` 表示不设硬上限，防止误开后付费却漏设限额） |
| `credit_warn_threshold` | `bigint` | `0` | 敞口预警阈值（单位：`1e-4`；`>0` 时达到即发管理员告警） |
| `enforce_credit_limit` | `bool` | `true` | 超授信策略：`true` 为硬熔断拒单；`false` 为软预警（仅告警，不中断线上请求） |
| `postpaid_currency` | `varchar(8)` | `'CNY'` | 结算币种：`CNY` / `USD` |
| `billing_cycle_day` | `int` | `1` | 每月账单日（1~28，默认每月 1 日出上月整月账单） |
| `postpaid_unbilled_minor` | `bigint` | `0` | 当前未出账累计金额（`1e-4` 单位，实时累加用于快速风控判定） |
| `postpaid_unpaid_minor` | `bigint` | `0` | 已出账但尚未核销的应付余额（`1e-4` 单位） |

> 注：同步扩展 `model.UserBase`（加入 `BillingMode`、`CreditLimit`、`EnforceCreditLimit`、`PostpaidCurrency`）并提升 `userCacheSchemaVersion`，确保纳入既有 `cacheMAC` 完整性校验。

### 3.2 新增四张后付费账务表

#### (1) `postpaid_pricing_rules`（后付费合同单价表）
解决不同平台同模型不同合同价的问题（例如 `zizidonghua` 的 `MiniMax-H3-MAX` 按 `0.06 元/秒` 结算，且未来可区分 480p / 768p / 1080p）。

- `id`, `user_id`（`0` 表示全局后付费默认价）, `model_name`, `resolution`（空字符串表示通配）, `billing_unit`（`per_second` / `per_request` / `per_image` / `per_token` / `quota_fallback`）, `currency`, `unit_price_minor`（`int64`，`1e-4` 单位，如 `0.06 元/秒` 存为 `600`）, `effective_from`, `effective_to`, `enabled`, `remark`, `created_at`, `updated_at`。
- 匹配优先级：`(user_id, model_name, resolution)` > `(user_id, model_name, '')` > 回退 NewAPI 既有模型定价 × 汇率。

#### (2) `postpaid_usage_items`（后付费计费明细表——对账唯一事实源）
每一笔**成功**的后付费调用/任务落一条不可篡改记录，永久保留：

- `id`
- `user_id`（索引）, `token_id`, `channel_id`
- `request_id`（关联 NewAPI 请求 ID）
- `external_task_id`（异步任务 ID，如 `cgt-...` / `task_...`；同步请求用 `req:<request_id>`）
- **唯一索引**：`uniq_postpaid_user_ext_task (user_id, external_task_id)` —— 严格保证回调与补偿幂等，绝不重复记账
- `protocol`（`v8_video` / `openai_video` / `ark_video` / `openai_chat` 等）
- `model_name`, `upstream_model_name`
- `status`（`billable` / `voided`，仅人工冲正才置为 `voided` 并留审计）
- `billable_seconds`（`int`，视频计费秒数）, `resolution`（如 `768p`）, `image_count`, `prompt_tokens`, `completion_tokens`
- `currency`, `unit_price_minor`, `amount_minor`（`int64`，精确到 `0.0001` 元）, `quota_equivalent`（折合 NewAPI quota，便于与原有看板汇总）
- `statement_id`（`*int`，`NULL` 表示未出账；出账时在事务内原子绑定）
- `completed_at`（任务成功时间戳，作为账期归属时间基准）, `created_at`

#### (3) `postpaid_statements`（后付费账单主表）
- `id`, `statement_no`（唯一，如 `ST-202612-0065`）
- `user_id`（索引）, `period_start`, `period_end`（左闭右开 `[period_start, period_end)`）
- `currency`, `total_items`, `total_billable_seconds`, `total_amount_minor`, `paid_amount_minor`
- `status`：`draft`（草稿，可重算/作废）→ `issued`（已出账，锁定金额）→ `partially_paid`（部分收款）→ `paid`（已结清）| `void`（作废，释放明细 `statement_id = NULL`）
- `issued_at`, `due_at`, `paid_at`, `operator_id`, `remark`, `created_at`, `updated_at`

#### (4) `postpaid_payments`（收款核销记录表）
- `id`, `statement_id`（索引）, `user_id`（索引）
- `amount_minor`, `currency`
- `payment_method`（`bank_transfer` / `alipay` / `wechat` / `credit_note` 等）
- `reference_no`（银行流水号/打款凭证号/发票号）
- `paid_at`, `operator_id`, `remark`, `created_at`

---

## 4. 计费与执行链路设计

### 4.1 统一敞口检查逻辑

定义某后付费用户的当前风险敞口：

$$\text{Exposure} = \text{postpaid\_unbilled\_minor} + \text{postpaid\_unpaid\_minor} + \text{in\_flight\_reserved\_minor}$$

每次发起请求前：
1. 若 `credit_limit == 0`：拒绝请求（防止误开启后付费但未配置授信）。
2. 若 `credit_limit > 0` 且 `Exposure + estimated_minor > credit_limit`：
   - `enforce_credit_limit == true`（硬熔断）：拒绝请求，返回明确错误码 `postpaid_credit_limit_exceeded`（HTTP `403`）。
   - `enforce_credit_limit == false`（软预警）：放行请求，同时按冷却窗口（如每小时最多一次）触发管理员超限告警。
3. 若 `credit_warn_threshold > 0` 且 `Exposure >= credit_warn_threshold`：触发管理员预警通知（复用现有邮件/Webhook 通知链路，带去重冷却）。

### 4.2 路径 A：NewAPI 标准计费链路（`/v1/videos` 百度词元所、文本/图片等）

1. 在 `service/funding_source.go` 新增 **`PostpaidFunding`** 实现 `FundingSource` 接口（`BillingSourcePostpaid = "postpaid"`）：
   - `PreConsume(amount)`：按上述敞口规则原子检查与预占（不校验 `users.quota > 0`，也不扣减 `users.quota`）。
   - `Settle(delta)`：同步请求在完成时写 `postpaid_usage_items` 并累加 `postpaid_unbilled_minor`；异步任务在 `RelayTaskSubmit` 仅做预占，待 `task_polling` 确认终态：
     - `SUCCESS`：释放预占，按实际时长/分辨率/合同单价写入 `postpaid_usage_items` 并累加 `postpaid_unbilled_minor`；
     - `FAILURE` / `CANCELLED`：全额释放预占，**不写计费明细**。
   - `Refund()`：请求未达上游或提交失败时原子释放预占。
2. 在 `service/billing_session.go` 的 `NewBillingSession` 入口优先判断：
   - 若 `user.BillingMode == "postpaid"`，直接创建 `PostpaidFunding` 会话，不走钱包余额校验（`userQuota <= 0`）分支。
3. 令牌校验（`model/token.go` 的 `ValidateUserToken`）：
   - 保持对 Token 状态、过期时间、IP 白名单、模型白名单的既有校验；
   - 后付费账号的常规生产 Key 建议设 `unlimited_quota = true`；若管理员特意给某个测试 Key 设了有限 `remain_quota`，仍生效用于防单 Key 滥用。

### 4.3 路径 B：`SurVideo` 桥接链路（字字动画 `/v8/videos/generations`、方舟 Seedance）

这是本次计划最关键的补齐点，采用**提交前置守卫 + 完工可靠回调 + 定时补偿对账**三层设计：

1. **提交前置守卫（`new-api-surdata/router/survideo-router.go`）**：
   - 在代理 `POST /v8/videos/generations`、`/v1/video/generations`、`/api/v3/contents/generations/tasks` 前：
     - 若用户为 `postpaid`，执行敞口检查（软预警放行+告警，硬熔断拒单）；
     - 向回环 `SurVideo` 透传内部头：`X-SurVideo-Token-Id`、`X-SurVideo-Protocol`（`v8_video` / `ark_video` / `openai_video`）、`X-SurVideo-Client-Model`（客户原始模型名，如 `MiniMax-H3-MAX`）。
2. **完工可靠回调（`SurVideo` → `NewAPI` 内部回环接口）**：
   - `SurVideo` 在 `taskRecord` 持久化 `TokenID`、`Protocol`、`ClientModel` 字段，并新增内部计费事件状态 `BillingNotified bool`。
   - 当任务在 `finishMedia` 成功进入 `succeeded` 终态时（仅成功任务触发；`failed`/`cancelled`/`expired` 不触发），`SurVideo` 异步向配置好的回环地址 `POST http://127.0.0.1:13000/internal/survideo/billing-events` 发送签名事件（鉴权复用 `SURVIDEO_PILOT_GATEWAY_KEY`，仅监听回环或校验内网来源）：
     ```json
     {
       "owner": "65",
       "token_id": 97,
       "task_id": "cgt-u43tfzlruofmmrstjykgrioq4l",
       "protocol": "v8_video",
       "client_model": "MiniMax-H3-MAX",
       "resolved_model": "MiniMax-H3",
       "duration": 5,
       "resolution": "768p",
       "ratio": "16:9",
       "completed_at": 1798026720
     }
     ```
   - 回调失败时复用 `SurVideo` 持久化重试机制（指数退避），收到 NewAPI `200 OK` 后标记 `BillingNotified = true`。
   - NewAPI 收到事件后：
     - 按 `postpaid_pricing_rules` 计算精确单价与 `amount_minor`；
     - 以 `(user_id, external_task_id)` 唯一约束幂等写入 `postpaid_usage_items`（重复推送直接返回 `200 OK` 而不重复累加）；
     - 同一事务内累加 `users.postpaid_unbilled_minor`，并同步写入一条 `logs`（`type = LogTypeConsume`，`other.billing_source = "postpaid"`），让原有 NewAPI 日志页面也能查到字字动画的每一次成功视频记录；
     - 触发敞口预警检查。
3. **定时补偿对账（兜底，确保零漏单）**：
   - `SurVideo` 提供内部只读接口 `GET /internal/billing/succeeded?since=<unix>&limit=500`（带 `SURVIDEO_PILOT_GATEWAY_KEY` 鉴权），返回 `survideo.db` 留存窗口内（7 天）所有 `succeeded` 任务摘要。
   - NewAPI 主节点（非 `slave`）后台定时任务每 10 分钟拉取一次最近 24 小时内的成功任务，对尚未写入 `postpaid_usage_items` 的任务自动补录，彻底消除单次网络抖动或重启导致的漏记风险。

---

## 5. 管理 API 与对账核销流程

所有接口仅限管理员访问，关键写操作纳入既有管理员操作审计日志（`audit_logs`）与二次验证策略：

| 接口 | 说明 |
| :--- | :--- |
| `PUT /api/user/:id/postpaid` | 切换预付费/后付费模式，设置授信上限、预警阈值、软/硬熔断策略、币种与账单日 |
| `GET /api/postpaid/pricing` / `PUT /api/postpaid/pricing` | 查询与配置用户/模型/分辨率合同单价 |
| `GET /api/postpaid/users/:id/summary` | 查看实时敞口：未出账金额、未结账单金额、总敞口、授信占比、今日/本月成功任务数与总秒数 |
| `GET /api/postpaid/usage` | 按用户/时间段/模型/协议/出账状态筛选明细；`format=csv` 直接导出对账表 |
| `POST /api/postpaid/statements/generate` | 按用户和账期生成草稿账单（事务内锁定时间窗内全部未出账 `postpaid_usage_items`） |
| `GET /api/postpaid/statements` & `GET /api/postpaid/statements/:id` | 账单列表、账单详情及关联明细 CSV/JSON 导出 |
| `POST /api/postpaid/statements/:id/issue` | 确认出账（`draft` → `issued`，将金额从 `postpaid_unbilled_minor` 结转到 `postpaid_unpaid_minor`） |
| `POST /api/postpaid/statements/:id/void` | 作废草稿/未收款账单（释放明细 `statement_id = NULL`，金额回滚至未出账） |
| `POST /api/postpaid/statements/:id/payments` | 登记收款核销（支持分批收款；扣减 `postpaid_unpaid_minor`，全额结清自动置 `paid`） |

### 月结标准操作流（以字字动画为例）
1. 将用户 `zizidonghua`（ID `65`）设为 `billing_mode = "postpaid"`、`postpaid_currency = "CNY"`、`enforce_credit_limit = false`（软预警，防止误触 401 被停用）、设定合理预警阈值（如 ¥5,000）与合同单价 `MiniMax-H3-MAX = 0.06 CNY/秒`；同时将 Token 97 设为 `unlimited_quota = true`。
2. 线上调用期间，每次成功生成自动写入 `postpaid_usage_items`，随时可查日/月累计秒数与应收；达到预警阈值时发通知给管理员。
3. 次月 1 日调用 `POST /api/postpaid/statements/generate` 生成上月账单并导出 CSV（含每条 `task_id`、完成时间、模型、分辨率、秒数、单价、金额），与字字动画平台月结单逐条核对。
4. 核对无误后执行 `issue` 出账；收到对公打款后执行 `payments` 核销并记录银行流水号，完成月结闭环。

---

## 6. 分阶段实施与验收计划

### 阶段一：后付费底座 + 全路径记账 + 合同定价（MVP，优先投产）
- **改动范围**：
  - `new-api-surdata`：`users` 扩展列、`postpaid_pricing_rules`、`postpaid_usage_items`、`PostpaidFunding`、`NewBillingSession` 路由、`survideo-router.go` 守卫与内部计费回调 + 定时补偿对账、基础管理与导出 API。
  - `SurVideo`：任务元数据透传与持久化、完工计费回调队列、内部只读补偿查询接口。
- **验收标准**：
  1. 单元测试与竞态测试（`go test -race`）：覆盖并发授信竞争、软预警 vs 硬熔断、重复回调幂等、失败/取消任务不入账、存量预付费用户零回归。
  2. 隔离环境联调：分别用 `/v8/videos/generations`（字字动画协议）和 `/v1/videos`（百度词元所协议）提交成功与失败任务，验证仅成功任务进入 `postpaid_usage_items`，金额精确等于 `秒数 × 0.06 元`，NewAPI 日志页可见，且重启进程后定时补偿无漏记、无重记。
  3. 生产发布：保留 `.before-postpaid-*` 备份，先更新主节点 `13000`（完成表迁移）再更新从节点 `13008` 与 `SurVideo`，**全程不重启 H3 推理 Worker**。

### 阶段二：月结账单生成、收款核销与敞口告警
- **改动范围**：
  - `new-api-surdata`：`postpaid_statements`、`postpaid_payments`、出账/作废/核销事务逻辑、月度自动出账定时任务（仅主节点）、敞口预警通知（含冷却防刷屏）。
- **验收标准**：
  1. 模拟跨月明细生成账单、重复生成防重、部分收款与全额结清、作废账单回滚未出账金额、账单 CSV 汇总与明细逐笔核对 100% 一致。
  2. 验证达到 `credit_warn_threshold` 时触发告警，且软预警账号线上调用不中断。

### 阶段三：Web 管理台 UI 与 B2B 客户只读账单页
- **改动范围**：
  - `new-api-surdata/web`：用户管理页增加后付费标识与配置弹窗；新增「后付费账单」菜单页（敞口总览、单价配置、出账、CSV 导出、核销弹窗）；后付费客户登录控制台展示只读本月未出账与历史账单。
- **验收标准**：
  1. 前端 lint/build 通过并嵌入二进制，普通预付费用户看不到后付费管理菜单，后付费用户只能只读查看自身账单且无法篡改授信/单价。

---

## 7. 风险与回滚

- **SQLite 并发写风险**：`postpaid_usage_items` 写入采用短事务；回调与定时补偿仅在主节点 `13000` 运行；如未来单机 QPS 增长明显，Schema 完全兼容 MySQL / PostgreSQL，可平滑迁移。
- **既有任务历史回填**：上线前字字动画仅产生 3 条测试视频（已在 `survideo.db` 中），可在阶段一上线时选择性排除测试期数据，从正式上线时间点开始计费。
- **回滚方案**：新增列均有默认值、新表独立，不破坏旧表结构；若需回滚，切回 `.before-postpaid-*` 二进制即可立即恢复旧版服务，且已落库的计费明细保留不丢失。

---

## 8. 实施前待确认事项

1. **超授信默认策略**：是否同意按账号可配置，且对字字动画这类“返错即自动停用”的平台默认启用**软预警（只告警不拒单）**，对普通直签后付费客户默认**硬熔断**？
2. **计价方式**：是否同意优先使用**独立合同单价表（支持人民币精确到 `0.0001` 元/秒）**，未配置时再回退到 NewAPI 现有美元倍率？
3. **上线节奏**：是否按 **阶段一 → 阶段二 → 阶段三** 顺序交付（先让后端后付费记账 + 月结出账/CSV 导出尽快给字字动画与百度词元所投入使用，再补 Web 管理页面），还是希望三阶段合并一次性上线？
