# 两种视频协议同时接入 MiniMax-H3 和 Seedance 2.5

AIComing 探活已实测把 Seedance 模型请求发送至旧 OpenAI 路径，NewAPI 在路由阶段返回 400。现有 H3 已可通过 OpenAI 视频路径及方舟任务路径创建和查询。Seedance 试点只能通过带 SurVideo 前缀的方舟路径使用。现在以请求协议决定字段和响应格式，以模型标识决定实际处理路径。

| 协议 | 创建入口 | MiniMax-H3 | doubao-seedance-2-5-260628 |
| --- | --- | --- | --- |
| OpenAI Videos 兼容格式 | /v1/videos、/v1/videos/generations | 沿用 Hailuo 原入口 | 转到隔离 SurVideo 的 OpenAI 格式适配 |
| 方舟任务格式 | /api/v3/contents/generations/tasks | 沿用 Hailuo 方舟入口 | 转到隔离 SurVideo 的方舟入口 |

1. 保留当前 /survideo/api/v3 兼容入口。桥接只覆盖精确的 Seedance 模型标识和 SurVideo 任务 ID，沿用 NewAPI Bearer 鉴权、现有用户白名单、模型限制、渠道和限流。将网关认证后的用户 ID 作为归属传给已配置的回环 SurVideo。H3 和其他已有模型保留原有处理链。拒绝访问其他账号任务。
2. OpenAI 路径接收 JSON 或常用 multipart，映射 prompt、seconds、size 和首帧参考；兼容旧入口携带方舟 content 的调用。提交只创建一次，查询返回 OpenAI 状态及视频信息，标准和旧下载路径均按任务归属提供文件。方舟入口继续使用原有 Seedance 参数、查询、列表、取消或删除及回调语义。同一 Seedance 任务在两个协议中返回同一任务 ID。现有 H3 计费和任务查询保持原路径。
3. 在两仓库进行请求、状态、文件下载、跨账号、模型权限、限流以及别的模型继续走既有路由的回归。确认 OpenAI 兼容范围以 SurData 提供的视频任务功能为准。OpenAI 原 Sora 服务不参与。编译 Linux、Windows 候选文件并记录两仓库本地 main 提交，隔离试点以四个协议与模型组合真实提交、查询和下载，在队列空闲时才切换服务。

参考 [OpenAI 视频创建](https://developers.openai.com/api/reference/resources/videos/methods/create)、[OpenAI 视频下载](https://developers.openai.com/api/reference/resources/videos/methods/download_content) 和 [方舟任务创建](https://console.volcengine.com/ark/region:cn-beijing/docs/create-video-generation-task-api)。

本地隔离 NewAPI 与 SurVideo 联调已验证两个模型分别通过 OpenAI 标准路径、OpenAI 旧路径和方舟任务路径提交、查询及下载。Seedance 的同一任务 ID 已切换协议查询，跨账号查询、下载拒绝，带 Range 的旧路径取回视频头。路由测试及 Linux、Windows 可执行文件编译均通过。上述为本地联调，公网生产仍需要运行切换与真实推理验收。

公网反代在北京时间 12 月 19 日 04:48:07 记录到 `POST /v1/videos/generations` 返回 400。同一时刻的 NewAPI 日志记录模型 `doubao-seedance-2-5-260628` 被 Hailuo 路由拒绝，随后 xAI 适配器报缺少 `prompt`。这是旧网关的视频路由和请求格式选择问题，在推理开始前发生。

发布先启动只监听回环地址的网关候选，使用从节点模式复用现有鉴权和任务数据库。用已经成功的 Seedance 隔离任务核验两协议共用 ID、查询、Range 下载及跨账号拒绝。通过后再启用独立回环中继，平滑加载 Nginx 视频路径配置，保持原网关执行后台任务。最后用隔离账号跑两个模型在两协议下的真实视频创建、查询和下载，并复测 AIComing 使用的旧提交路径。任何健康检查失败时保留或恢复现网反代路径。

## 公网验收

已平滑加载视频路由配置，共享网关主进程和 H3 推理进程没有重启。候选网关和回环中继已设为开机启动。通过隔离账号提交以下四秒 480p 视频，逐项查询成功并经公网下载 MP4。

| 协议与入口 | 模型 | 任务 ID |
| --- | --- | --- |
| OpenAI Videos | MiniMax-H3 | task_Tiwvlye6TdEoWjCMPy1pAp0Khwml1dAE |
| OpenAI Videos | Seedance 2.5 | cgt-6iz74ukry3rvrjq6neqdgybq25 |
| 方舟视频任务 | MiniMax-H3 | task_0YF21b9zeg2PU7M9xkBJMiRCGJ45dUoE |
| 方舟视频任务 | Seedance 2.5 | cgt-4chgjx4qt5qnysvdfiyvlqdwpe |
| 旧版 OpenAI 视频提交路径，方舟请求体 | Seedance 2.5 | cgt-y47rnyg5hmmpptl2zrq4trs5rd |

对 Seedance 任务验证了跨协议查询、Range 下载及另一隔离账号查询和下载返回 404。H3 历史任务可通过三条公开路径查询。MiniMax-H3 方舟提交初次因隔离验收账号额度不足返回 403，补足该账号后提交与下载通过。AIComing 的账号配置和额度沿用原值。这次验收覆盖上述真实文生请求和任务交付流程。

## 方舟根路径的鉴权响应

公网验证发现，缺失或无效凭证时，方舟根路径的创建与单任务查询返回 HTTP 401，但错误结构来自 NewAPI 通用入口。已上线的方舟列表、删除及 SurVideo 前缀使用方舟的错误结构。方舟公开规范将这类错误标为 AuthenticationError。

在原生插件路由注册时按方舟任务路径选择现有鉴权错误格式。选择依据为注册路径，鉴权阶段不需要读取用户请求正文。继续使用 NewAPI 凭证验证和原有账号、模型及任务归属校验。回归覆盖创建、查询、列表、删除和非方舟对照路径，编译 Linux 和 Windows 网关，使用隔离候选验证缺失和无效凭证，再检查公网切换后的鉴权和历史任务归属。[方舟错误码](https://docs.volcengine.com/docs/ark/error-codes?lang=zh)

公网验证通过。根路径和 SurVideo 前缀各有 8 组缺失或无效凭证的 401 检查，OpenAI Videos 另有两组对照。两个隔离账号复核了同一真实历史任务的跨协议查询、Range 下载和跨账号 404。MiniMax-H3 的历史任务在方舟、OpenAI 及旧入口均可查询。以独立网关实例发布，平滑加载视频反代路径，原视频网关入口保留用于回滚。

### 已确认的 Endpoint ID 缺口

方舟的 model 字段也接收已配置的 Endpoint ID。SurVideo 单进程已有可选的 endpoint-id 参数，当前公网试点未设置该参数，NewAPI 双协议桥只匹配标准模型 ID。后续应仅识别已配置的别名，沿用本地模型权限和任务归属，并验证别名请求可创建、查询和按模型筛选。方舟用户现有 Endpoint ID 要在本地建立明确映射。[方舟创建视频任务文档](https://console.volcengine.com/ark/region:cn-beijing/docs/create-video-generation-task-api)

### 本地 Endpoint ID 映射实施

通过 NewAPI 的 SURVIDEO_PILOT_ENDPOINT_IDS 配置一组逗号分隔的 Endpoint ID。SurVideo 以可重复的 -endpoint-id 参数注册同一组 ID。启用前用相同的值检查两端配置。方舟、OpenAI 标准和旧提交入口只识别已配置 ID，继续执行标准 Seedance 模型的渠道和凭证校验，其他模型及未登记 ID 仍由原路由处理。

传给 SurVideo 的请求保留原始 model。任务查询返回执行模型，任务存储保留原 Endpoint ID，以便列表筛选、优先级及 Draft 复用按 Endpoint 处理。回归以至少两个登记 ID 覆盖创建、查询、筛选、媒体下载、另一账号的访问拒绝以及无权限凭证。验证原模型 ID 和 MiniMax-H3 的既有路径。编译两个项目和两个平台，再用隔离账号验收本地登记的测试 ID。

本地独立进程和临时 SQLite 联调通过两个登记 ID 在三条提交路径上的真实请求及 FFmpeg 产物下载。按 Endpoint 筛选分隔两组任务。H3 专用凭证不能提交别名请求，另一账号不能读取别名任务，标准模型名与 MiniMax-H3 路由回归通过。两项目 Linux 与 Windows 可执行文件已编译。

公网视频入口已启用两个隔离验收 ID。ep-surdata-seedance-acceptance-a 经方舟入口生成任务 cgt-dsjiql7wulj6nefrpc4ax74f2u，ep-surdata-seedance-acceptance-b 经 OpenAI Videos 入口生成任务 cgt-wgugk3yiuwtkyebg4zqex5lv2z。两条四秒 480p 视频均通过真实生成、跨协议查询、按 Endpoint 筛选、Range 和完整 MP4 下载。另一隔离账号查询和下载均为 404，两个 Endpoint 的列表均为空。MiniMax-H3 历史任务通过候选的三条视频路径复核。本地 Draft 回归另验证了原 Endpoint 可转正式片，另一 Endpoint 或账号不能复用。发布通过视频反代平滑切换，原 NewAPI 主进程及 H3 直连未重启。

## 已登记模型的权限拒绝

公网用仅有 MiniMax-H3 权限的隔离凭证提交已登记的 Seedance Endpoint ID，方舟根路径返回 400 InvalidParameter。原因是网关把模型识别和权限判断放在同一步，权限被拒绝后请求落到原生插件分支。

先识别标准 Seedance 模型名或本地登记的 Endpoint ID，再执行现有用户、渠道和模型授权校验。方舟提交在权益不满足时返回 403 AccessDenied，OpenAI 视频入口返回 403 和网关的 access_denied 错误结构。保留查询与下载的任务归属校验和 404 响应，未登记的请求继续进入既有插件。验证两个名字、三条提交路径、未登录凭证、H3 回退及合法任务。编译 Linux 和 Windows，隔离验收并切换视频入口。[方舟错误码](https://console.volcengine.com/ark/region:cn-beijing/docs/error-codes)

已在备用 NewAPI 实例验收并平滑切换视频转发。公网 12 组测试均以仅有 H3 权限的隔离凭证执行，标准 Seedance 模型及两个已登记 Endpoint ID 在方舟、OpenAI Videos、旧视频入口和 SurVideo 前缀均返回 HTTP 403。方舟根路径为 AccessDenied，OpenAI 两条路径为 access_denied。授权隔离账号复验了标准和 Endpoint ID 任务的跨协议查询、Range 下载和跨账号 404。MiniMax-H3 三条公开路径的历史任务查询也通过。原 NewAPI 主进程和 SurVideo 试点进程未重启。


## 方舟提交的字段错误与请求关联

已获 Seedance 权限的调用在方舟根路径缺少 model 或无法解析 JSON 时，网关直接返回方舟错误结构。解析成功且明确指定其他模型的请求继续沿用原插件。通过网关通道处理的 SurVideo 方舟同步错误携带网关生成的请求 ID。通过隔离账号验证缺字段、字段值错误、畸形 JSON、请求关联和旧任务归属。使用官方 SDK 验证错误对象能读取 code、type 和 param。

发布时将 SurVideo 前缀下的视频任务路径一并切到已验证的网关，确保同一错误格式和请求关联适用于原路径。素材入口、H3 直连和其他网关业务沿用既有入口。

公开根路径及 SurVideo 前缀共八组参数错误通过。官方 Python SDK 在公网捕获 ArkBadRequestError，读取 InvalidParameter、BadRequest、resolution，返回的网关请求 ID 与错误消息一致。反代平滑切换视频路径，保留原主网关、上一视频槽位和 H3 服务。

### 方舟视频请求 ID 响应头

线上缺失凭证和无效凭证请求均返回 HTTP 401、AuthenticationError 和 Unauthorized。方舟同时返回 X-Request-ID，SurData 当前仅返回 X-Oneapi-Request-Id。

在 NewAPI 请求 ID 中间件为标准和 SurVideo 前缀的方舟视频任务路径增加 X-Request-ID，值与既有服务端 ID 一致。保持其他协议的原有响应头，验证客户端自带的 ID 不进入响应、鉴权错误正文可用同一 ID 关联，并验证成功查询与列表。编译受影响的 NewAPI 可执行文件，先用独立进程联调，再复查公网两种路径。[OWASP 鉴权错误输出](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html#authentication-and-error-messages)

本地聚焦用例已通过，并用独立网关进程与临时 SQLite 库复核标准和 SurVideo 前缀两条路径的缺失及无效凭证响应。新增 X-Request-ID 与既有网关头和错误正文一致。两条授权转发用例确认上游关联 ID 一致。Windows、Linux 已编译。完整 SurVideo 路由筛选中，旧的标准 H3 回退测试因夹具缺少数据库而失败，使用修改前的文件复现。公网回归待发布。

公网部署补充方案。GPU 机的候选包通过当前中继传输缓慢，先在 llm.surdata.io 的视频路径增加过渡响应头。仅当请求为方舟视频任务路径且上游无 X-Request-ID 时，才把上游 X-Oneapi-Request-Id 作为 X-Request-ID 返回。其他上游响应保持既有代理行为。原地保留配置备份，先做 nginx -t，再 reload。用本机 TLS 和公网各核对两条路径的 401、两种请求 ID 与正文一致性、OpenAI 路径没有新增响应头。验证失败即恢复旧配置。网关候选版日后启用同名响应头时，反代不会重复添加。

公网已通过反代启用补充响应头，配置通过 nginx -t 并保留原配置备份。标准和 SurVideo 前缀路径各以缺失与无效凭证验证 HTTP 401、AuthenticationError、Unauthorized、单个 X-Request-ID 与网关头及正文一致。普通 OpenAI Videos 鉴权仍维持原有错误格式。GPU 网关候选包未切换，慢速传输已停止。

公网扩大为 16 个无权限用例。标准与 SurVideo 前缀分别验证提交、列表、详情、删除，缺失及无效凭证均返回 HTTP 401，响应只含单个 X-Request-ID，服务端 ID 与原网关头、错误正文一致，客户端传入 ID 不被采用。反代日志确认已生成的机械师短片在该轮发布前已有列表及详情 200、跨账号详情 404。发布后的带凭证复核仍待 GPU 管理连接恢复。
