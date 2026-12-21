<div align="center">

![new-api](/web/public/logo.png)

# New API

## SurData 部署说明

- 文本协议兼容：已为 vLLM 类型渠道接通 Anthropic `POST /v1/messages/count_tokens`。沿用网关鉴权、模型限制和渠道路由，并按模型映射调用 vLLM 原生计数；该请求不执行生成或推理扣费。上游缺少计数端点时明确返回不支持。已通过本地原生计数转发测试和完整 New API 可执行文件编译。已在 GPU 服务器部署 `32ea0e7`，并用 `glm-4.7-flash` 验证公网 Chat Completions、Responses 和 Messages 的普通与流式调用，均返回 HTTP 200 并正常结束。Count Tokens 使用 vLLM 0.33.0 原生计数，公网返回 HTTP 200；样例返回的 14 个输入 Token 与同一输入的 Messages 用量一致，计数前后测试 Key 的额度与已用量均未变化，匿名请求返回 401，尝试调用未授权模型返回 403。其他模型和非文本协议未验证，见[实施计划](PLAN-surdata-text-protocols-20261215.md)。

- 基于 New API v1.0.0-rc.52；站点名称、Logo 和 About 通过系统设置管理。
- 首次访问默认英文；用户手动选择的语言保存在浏览器中。
- 公开导航和登录页使用横向 Logo 布局，适配 SurData 字标。
- 前端变更及验证按 [实施计划](PLAN-surdata.md) 执行；后端、模型服务和网关协议未修改。
- 已完成：前端生产构建、类型检查、语言回归测试及包含前端的 New API 程序编译。
- 已完成：源码公开于 https://github.com/AlexNebula/new-api-surdata；About 保留上游署名和项目链接。
- 已完成：部署最新版 Logo 布局，验证公网 About、英文界面、中文切换及刷新后的语言保持；静态资源由反代机本地提供。
- 本次品牌和语言工作无待完成项。
- 文档入口调整：已关闭导航文档入口、替换默认页脚并删除首页文档按钮；已构建、部署并验证，About 中的上游署名和项目链接保留。

- 推理取消传播：同步 JSON 转发采用客户端请求上下文，客户端断开后取消等待上游响应。已通过流式与非流式回归、完整程序构建及独立网关断开验证。GPU 测试机尚未替换该版本。

- KVV 工具 Schema：`e2e/kvv-tool-schema.js` 可手动导入并绑定隔离测试渠道。固定用例中，98 个流式与非流式请求保持工具定义和选择参数并成功转发，20 个不可终止递归请求返回 HTTP 400，普通渠道对照 20 个请求全部转发。完整原版 KVV 工具套件复测待完成。
- KVV Walle 规范化：隔离通道可显式配置 `walle_tool_schema` 参数覆盖。该操作使用 Walle v0.1.19 Lite 校验和 Canonical Schema，保留工具选择与调用体的其他字段。已离线核对原版 59 个补充 Schema，并验证 213 个常规 Schema 的接受行为。物理机复测待完成。
- 公开模型广场：已支持由管理员通过 `PUT /api/option/` 设置 `model_square_setting.public_catalog`。值是 JSON 数组，例如 `[{"model_name":"GLM-4.7-Flash","precisions":["BF16","FP8","INT4"]}]`。配置中的顺序即卡片顺序。设为 `[]` 恢复根据渠道生成的公开广场。账号模型列表、计费和推理路由仍使用现有渠道与分组。新增的目录卡片只显示型号和精度。 已完成前后端构建、目录与分组回归和公网浏览器验收。SurData 当前配置包括 GLM-4.7-Flash（BF16、FP8、INT4）、Kimi-VL-A3B-Thinking、Kimi-VL-A3B-Instruct、DeepSeek-R1-Distill-Qwen-14B。试用账号只列出 Thinking，调用其余三个型号返回 HTTP 403。

### 按模型路由与推理过载保护

已完成：New API 从当前请求有权使用的模型、分组和路由约束中选择后端。优先选择有新鲜指标并确认未满的副本，跳过确认已满的副本，即使空闲副本的渠道优先级较低。确定未满的副本之间沿用渠道优先级和权重。没有确认未满的副本时，允许尝试指标未知的候选。只有所有合格候选均有新鲜的过载证据，才返回 HTTP `503`、`inference_replicas_overloaded` 和 `Retry-After: 1`。显式渠道绑定和严格会话绑定仍限定候选范围。

在启动环境变量 `NEW_API_INFERENCE_LOAD_LIMITS` 中，用渠道 ID 关联该渠道实际转发的副本及其可从 New API 访问的 `/metrics` 端点。以下阈值仅用于说明格式：

```sh
NEW_API_INFERENCE_LOAD_LIMITS='{"1":{"metrics_port":18184,"max_waiting":16,"max_running":64,"max_queue_time_seconds":2},"2":{"metrics_url":"http://gpu-node-2:8000/metrics","max_waiting":16,"max_running":64,"max_queue_time_seconds":2}}'
```

`metrics_port` 是本机回环端口的简写。远端使用 HTTP(S) `metrics_url`。指标 URL 由运维配置，仅用于只读采样，不携带推理凭据，不跟随重定向。每个独立、可路由的 vLLM 副本对应一个渠道。若渠道的 vLLM API 自己在多个 DP 引擎间分流，设置 `expected_engines` 为该 API 覆盖的引擎数，并使用与推理入口匹配的指标端点。同一端点中任一引擎可用时该渠道可用，所有预期引擎确认过载时该渠道才算满。

任一阈值设置为 `0` 即关闭该项。网关在后台采样，缺少或超过 5 秒的样本按未知处理。排队时间是每个引擎在两次采样之间新增的排队直方图观测的均值，队列清空后清除。当前队首已等待多久需要 vLLM 另行提供。采样式判断无法保证瞬时并发硬上限。

本地验证：模拟独立的两个指标与推理端点，验证首选副本满载时改选、全部满载时返回过载 503、排空后恢复，以及拒绝时不触发上游调用。数据库和内存缓存选路测试同时验证了模型隔离、分组权限和未知指标回退。

待完成：真实集群阈值校准、远端指标连通性验证和生产部署。本次不需要修改 vLLM。

**An AI gateway for models, applications, and agents**

<p align="center">
  <a href="./README.zh_CN.md">简体中文</a> |
  <a href="./README.zh_TW.md">繁體中文</a> |
  <strong>English</strong> |
  <a href="./README.fr.md">Français</a> |
  <a href="./README.ja.md">日本語</a>
</p>

<p align="center">
  <a href="https://raw.githubusercontent.com/Calcium-Ion/new-api/main/LICENSE">
    <img src="https://img.shields.io/github/license/Calcium-Ion/new-api?color=brightgreen" alt="license">
  </a><!--
  --><a href="https://github.com/Calcium-Ion/new-api/releases/latest">
    <img src="https://img.shields.io/github/v/release/Calcium-Ion/new-api?color=brightgreen&include_prereleases" alt="release">
  </a><!--
  --><a href="https://hub.docker.com/r/CalciumIon/new-api">
    <img src="https://img.shields.io/badge/docker-dockerHub-blue" alt="docker">
  </a>
  <a href="https://atomgit.com/QuantumNous/new-api" target="_blank">
    <img alt="AtomGit G-Star" src="https://atomgit.com/QuantumNous/new-api/star/badge.svg"/>
  </a>
</p>

<p align="center">
  <a href="https://trendshift.io/repositories/20180" target="_blank">
    <img src="https://trendshift.io/api/badge/repositories/20180" alt="QuantumNous%2Fnew-api | Trendshift" style="width: 250px; height: 55px;" width="250" height="55"/>
  </a>
  <br>
  <a href="https://hellogithub.com/repository/QuantumNous/new-api" target="_blank">
    <img src="https://api.hellogithub.com/v1/widgets/recommend.svg?rid=539ac4217e69431684ad4a0bab768811&claim_uid=tbFPfKIDHpc4TzR" alt="Featured｜HelloGitHub" style="width: 250px; height: 54px;" width="250" height="54" />
  </a><!--
  -->
  <a href="https://atomgit.com/QuantumNous/new-api" target="_blank">
    <img alt="AtomGit G-Star" src="https://atomgit.com/QuantumNous/new-api/star/new_badge.svg" width="250" height="55" />
  </a>
</p>

<p align="center">
  <a href="#screenshots">Screenshots</a> •
  <a href="#capabilities">Capabilities</a> •
  <a href="#quick-start">Quick start</a> •
  <a href="#deployment">Deployment</a> •
  <a href="#development">Development</a> •
  <a href="#documentation">Documentation</a>
</p>

</div>

---

## 📝 Project Description

New API is a self-hosted AI gateway for applications, agents, and teams. Connect upstream model services, expose a consistent API to your clients, and manage routing, access, usage, and costs in one place.

Use it to share authorized model access across a team, switch providers without configuring every client again, or operate a private multi-model service with a web console. Upstreams include OpenAI, Anthropic, Google Gemini, Azure OpenAI, AWS Bedrock, Vertex AI, DeepSeek, Qwen, and other compatible services.

> [!IMPORTANT]
> - This project is intended solely for lawful and authorized AI API gateway, organization-level authentication, multi-model management, usage analytics, cost accounting, and private deployment scenarios.
> - Users must lawfully obtain upstream API keys, accounts, model services, and interface permissions, and must comply with upstream terms of service and applicable laws and regulations.
> - Users should ensure their use complies with upstream terms of service and applicable laws and regulations.
> - When providing generative AI services to the public, users should comply with applicable regulatory requirements and fulfill all filing, licensing, content safety, real-name verification, log retention, tax, and upstream authorization obligations required by their jurisdiction.

<!-- -->

> [!WARNING]
> When operating this project as a public generative AI service or API resale service, users should first complete all required filing, licensing, content safety, real-name verification, log retention, tax, payment, and upstream authorization obligations.

---

<a id="screenshots"></a>

## Screenshots

Accounts, channels, plugin installation states, usage, prices, and costs shown below are simulated data. The marketplace displays the official plugin catalog. Click an image to view it at full size.

| Usage dashboard | Plugin marketplace |
| --- | --- |
| [![Usage dashboard with simulated requests, costs, and performance metrics](assets/screenshots/dashboard.en.jpg)](assets/screenshots/dashboard.en.jpg) | [![Official plugin marketplace with simulated installation status](assets/screenshots/plugin-marketplace.en.jpg)](assets/screenshots/plugin-marketplace.en.jpg) |
| **Model square** | **Usage logs** |
| [![Model square with simulated model pricing and availability](assets/screenshots/models.en.jpg)](assets/screenshots/models.en.jpg) | [![Usage logs with simulated tokens, costs, and response times](assets/screenshots/usage-logs.en.jpg)](assets/screenshots/usage-logs.en.jpg) |

---

## 🤝 Trusted Partners

<p align="center">
  <em>No particular order</em>
</p>

<p align="center">
  <a href="https://www.cherry-ai.com/" target="_blank">
    <img src="./docs/images/cherry-studio.png" alt="Cherry Studio" height="80" />
  </a><!--
  --><a href="https://github.com/iOfficeAI/AionUi/" target="_blank">
    <img src="./docs/images/aionui.png" alt="Aion UI" height="80" />
  </a><!--
  --><a href="https://bda.pku.edu.cn/" target="_blank">
    <img src="./docs/images/pku.png" alt="Peking University" height="80" />
  </a><!--
  --><a href="https://www.aliyun.com/" target="_blank">
    <img src="./docs/images/aliyun.png" alt="Alibaba Cloud" height="80" />
  </a><!--
  --><a href="https://io.net/" target="_blank">
    <img src="./docs/images/io-net.png" alt="IO.NET" height="80" />
  </a>
</p>

---

## 🙏 Special Thanks

<p align="center">
  <a href="https://www.jetbrains.com/?from=new-api" target="_blank">
    <img src="https://resources.jetbrains.com/storage/products/company/brand/logos/jb_beam.png" alt="JetBrains Logo" width="120" />
  </a>
</p>

<p align="center">
  <strong>Thanks to <a href="https://www.jetbrains.com/?from=new-api">JetBrains</a> for providing free open-source development license for this project</strong>
</p>

---

<a id="capabilities"></a>

## Capabilities

| Area | What you can do |
| --- | --- |
| Model access | Use OpenAI Chat Completions, Responses, Anthropic Messages, and Gemini APIs; stream responses and use tools, reasoning, and multimodal inputs where supported |
| Routing | Configure model mappings, channel priorities and weights, retries, channel affinity, and multiple upstream keys |
| Usage and costs | Manage quotas, subscriptions, usage logs, cache accounting, and expression-based pricing for different usage tiers |
| Access control | Manage users, groups, fine-grained permissions, and API key restrictions; use OAuth/OIDC, passkeys, two-factor authentication, and login session management |
| Asynchronous tasks | Extend image, video, and other task APIs with JavaScript plugins, including task status and output retrieval |
| Web console | Configure channels and models, inspect usage and audit logs, and try models in the playground; available in English, Simplified Chinese, Traditional Chinese, French, Japanese, Russian, and Vietnamese |

### Protocols and endpoints

| Interface | Common endpoints |
| --- | --- |
| OpenAI Chat / Responses | `POST /v1/chat/completions`, `POST /v1/responses` |
| Anthropic Messages | `POST /v1/messages` |
| Gemini | `POST /v1beta/models/{model}:generateContent`, `POST /v1beta/models/{model}:streamGenerateContent` |
| Realtime / Responses WebSocket | `GET /v1/realtime`, `GET /v1/responses` (WebSocket upgrade) |
| Images / audio | `/v1/images/generations`, `/v1/images/edits`, `/v1/audio/speech`, `/v1/audio/transcriptions`, `/v1/audio/translations` |
| Embeddings / rerank | `POST /v1/embeddings`, `POST /v1/rerank` |
| Task plugins | `POST /v1/tasks/{pluginKey}`, `GET /v1/tasks/{taskId}`, plus routes declared by each plugin |

[RelayKit](./relaykit/README.md) provides request, response, and streaming conversion between the four text protocols. Available features depend on the channel, upstream model, and conversion path; protocol-specific tools and fields may not map exactly. WebSocket support also requires a compatible upstream and channel configuration.

This README describes the current source tree. Check the release notes for the version you deploy.

<a id="quick-start"></a>

## Quick start

### Try locally with Docker

This starts a single instance with SQLite and binds it to localhost:

```bash
mkdir -p data
docker run --name new-api -d --restart unless-stopped \
  -p 127.0.0.1:3000:3000 \
  -e TZ=Asia/Shanghai \
  -v "$(pwd)/data:/data" \
  calciumion/new-api:latest
```

Open [http://localhost:3000](http://localhost:3000) and complete the setup wizard to create the administrator account. The `data` directory persists the SQLite database across container replacements.

### Make your first request

1. Add a channel with your upstream API key, available models, and group assignment; run a channel test.
2. Configure model pricing and ensure the user has quota or a valid subscription.
3. Create an API key in the console with access to the same group and models.
4. Set your client's base URL to `http://localhost:3000/v1` for OpenAI-compatible clients and use the **New API-issued key**.

Set `NEW_API_KEY` in your shell to that key. List the models accessible to it:

```bash
curl --fail-with-body http://localhost:3000/v1/models \
  -H "Authorization: Bearer ${NEW_API_KEY}"
```

Then call Responses, replacing `your-enabled-model` with an enabled model that supports this interface:

```bash
curl --fail-with-body http://localhost:3000/v1/responses \
  -H "Authorization: Bearer ${NEW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"your-enabled-model","input":"Hello!"}'
```

<a id="deployment"></a>

## Deployment

### Docker Compose

The repository's [Compose configuration](./docker-compose.yml) starts **New API + PostgreSQL + Redis** by default. It also contains examples for MySQL and a separate ClickHouse log database.

```bash
git clone https://github.com/QuantumNous/new-api.git
cd new-api
```

Before starting, edit `docker-compose.yml`: replace the database and Redis example passwords in both the services and connection strings, and set a persistent random `SESSION_SECRET` (generate one with `openssl rand -hex 32`). For an HTTPS console, configure `SESSION_COOKIE_SECURE=true` and `SESSION_COOKIE_TRUSTED_URL` with its exact public HTTPS origin.

```bash
docker compose up -d
docker compose logs -f new-api
```

### Storage and configuration

| Component | Options |
| --- | --- |
| Main database | SQLite, MySQL ≥ 5.7.8, or PostgreSQL ≥ 9.6 |
| Separate log database | Configure with `LOG_SQL_DSN`; also supports ClickHouse |
| Cache | Optional Redis plus in-memory caching; use shared Redis when application nodes need shared rate limits |
| Container platforms | Linux amd64 / arm64 |

| Variable | Purpose |
| --- | --- |
| `SQL_DSN` | Main database connection; unset uses SQLite |
| `LOG_SQL_DSN` | Optional separate log database connection |
| `REDIS_CONN_STRING` | Redis connection string |
| `SESSION_SECRET` | Persistent authentication secret; all nodes must use the same value |
| `CRYPTO_SECRET` | Defaults to `SESSION_SECRET`; nodes sharing Redis must use the same effective value |
| `SESSION_COOKIE_SECURE` | Set to `true` for an HTTPS console; enables Secure refresh cookies and strict refresh/logout origin checks |
| `SESSION_COOKIE_TRUSTED_URL` | Required in Secure mode: comma-separated exact HTTPS origins, without paths or wildcards; leave unset for local HTTP |
| `TRUSTED_PROXIES` | Trusted reverse-proxy IPs/CIDRs, or `none`; explicitly configure for your network |

See the [environment example](./.env.example), [environment reference](https://docs.newapi.ai/en/docs/installation/config-maintenance/environment-variables), and [authentication and session guide](./docs/authentication.md) for full configuration. Configure container variables in Compose's `environment` or `env_file`; copying `.env.example` alone does not inject variables into the container.

For production, put the console behind HTTPS and configure your reverse proxy for streaming and WebSocket upgrades. Persist and back up the database and mounted data. Multi-node deployments must share the main database and authentication secrets; separate Redis instances or in-memory rate limiters count limits independently per node. The session guide describes propagation behavior for each topology.

Pin an image version from [Releases](https://github.com/QuantumNous/new-api/releases), review its upgrade notes, and back up before upgrading. The `latest` tag follows published builds and can change; migrations and compatibility must be assessed for your existing installation.

<a id="development"></a>

## Development and extensions

The backend uses Go and Gin. The web console uses React 19, TypeScript, Rsbuild, TanStack, and Tailwind CSS 4. Use Bun for frontend dependencies and scripts; see [go.mod](./go.mod) for the Go language baseline and [Dockerfile](./Dockerfile) for the container build toolchain.

Build the frontend before starting the backend, which embeds `web/dist`:

```bash
# Repository root
cd web
bun install --frozen-lockfile
bun run build
cd ..
go run .
```

In a second terminal, start the frontend development server:

```bash
cd web
bun run dev -- --port 5173
```

Open [http://localhost:5173](http://localhost:5173); the development server proxies API requests to the backend on port 3000. For a containerized development backend, see [docker-compose.dev.yml](./docker-compose.dev.yml) and the `make dev` target in [makefile](./makefile).

| Location | Responsibility |
| --- | --- |
| `router/`, `middleware/`, `controller/` | HTTP routes, access checks, and API handlers |
| `relay/` | Upstream adapters and request routing |
| `service/`, `model/` | Business logic and persistence |
| [relaykit/](./relaykit/README.md) | Independently buildable Go module for protocol DTOs and conversions |
| [plugins/tasks/](./plugins/tasks/) | JavaScript task plugins; see [Task Plugin API v1](./pluginkit/v1.md) for authoring and host boundaries |
| `web/` | Web console; see [frontend conventions](./web/AGENTS.md) |
| [electron/](./electron/README.md) | Desktop wrapper and packaging |

Read [AGENTS.md](./AGENTS.md) before contributing. Run checks appropriate to your change, including `make test` for the Go modules and `bun check -b`, `bun run lint`, `bun run test`, and `bun run build` in `web/` for frontend changes. Changes to RelayKit must also pass `GOWORK=off go build ./...` from `relaykit/`.

<a id="documentation"></a>

## Documentation and community

| Resource | Link |
| --- | --- |
| Official documentation | [Guides](https://docs.newapi.ai/en/docs) · [Installation](https://docs.newapi.ai/en/docs/installation) · [API reference](https://docs.newapi.ai/en/docs/api) |
| Project exploration | [DeepWiki](https://deepwiki.com/QuantumNous/new-api) |
| Questions and discussion | [FAQ](https://docs.newapi.ai/en/docs/support/faq) · [Community](https://docs.newapi.ai/en/docs/support/community-interaction) |
| Bugs and feature requests | [GitHub Issues](https://github.com/QuantumNous/new-api/issues) |
| Security reports | Follow the [security policy](./.github/SECURITY.md) for private reporting |

For bug reports, include the version, deployment method, reproduction steps, and redacted logs. Documentation, translations, provider integrations, and focused regression tests are all welcome contributions.

---

## 🔗 Related Projects

### Upstream Projects

| Project | Description |
|------|------|
| [One API](https://github.com/songquanpeng/one-api) | Original project base |
| [Midjourney-Proxy](https://github.com/novicezk/midjourney-proxy) | Midjourney interface support |

### Supporting Tools

| Project | Description |
|------|------|
| [new-api-key-tool](https://github.com/Calcium-Ion/new-api-key-tool) | Key quota query tool |
| [new-api-horizon](https://github.com/Calcium-Ion/new-api-horizon) | New API high-performance optimized version |

---

## 📜 License

This project is licensed under the [GNU Affero General Public License v3.0 (AGPLv3)](./LICENSE).

Additional terms under AGPLv3 Section 7 apply. Modified versions must preserve
the author attribution notice `Frontend design and development by New API
contributors.` in the appropriate legal notices and in any prominent about,
legal, footer, or attribution location presented by the user interface.

Modified versions that present a user interface must also preserve a visible
link to the original project: <https://github.com/QuantumNous/new-api>.

This is an open-source project developed based on [One API](https://github.com/songquanpeng/one-api) (MIT License).

If your organization's policies do not permit the use of AGPLv3-licensed software, or if you wish to avoid the open-source obligations of AGPLv3, please contact us at: [support@quantumnous.com](mailto:support@quantumnous.com)

See [NOTICE](./NOTICE) and [third-party licenses](./THIRD-PARTY-LICENSES.md) for attribution and dependency notices.

---

## SurData MiniMax H3 视频服务

本机 H3 INT8 适配服务复用 Hailuo 任务插件和 OpenAI 视频接口。文生有声视频的时长范围和分辨率档位由运行配置控制，默认 768p、10 秒。AIComing 和百度词元所使用独立账号、分组和额度。部署和回滚方式见 [MiniMax H3 部署说明](deploy/minimax-h3/README.md)。

已完成本机异步任务、公网提交和轮询、带签名的成片读取以及 HTTP Range 下载联调。原任务可在适配器接管后按已保存的 ComfyUI 任务 ID 继续处理。生产结算价、持续负载、重启后的整机恢复及更多视频规格待验证。

2026-12-17 公网验收使用 AIComing 专用 Key 提交新任务，查询达到 `completed`，以 HTTP 206 分段下载完整的 6,734,500 字节 MP4，SHA-256 与推理节点产物一致。成片为 1344×768、243 帧、24 fps、双声道。百度词元所正式和测试 Key 均验证了模型发现及账号隔离，平台端的视频接入验收仍待确认。

AIComing 使用旧版 OpenAI 视频提交路径 `POST /v1/videos/generations`。该入口按模型将 MiniMax-H3 分配给 Hailuo 插件，沿用现有 OpenAI 视频请求字段和用量计费。可以用 `GET /v1/videos/{id}` 或 `GET /v1/videos/generations/{id}` 查询。已通过路由、插件及中间件测试，Linux 和 Windows 编译通过。Hailuo 1.5.3 已在网关启用。使用 AIComing 专用凭证从公网旧版路径提交成功，两个查询地址均返回 completed，带签名的下载地址支持 Range 并已完整取回 597,666 字节的 MP4。实测为 832×480、4 秒、96 帧。AIComing 平台侧的检测结果由其审核系统单独确认。

H3 自部署渠道可启用 `size: "宽x高"`。推理画布向上对齐至 32 像素，MP4 居中裁回请求尺寸，查询随成片返回精确宽高。常用档位包括 720p、1080p 和 4K，允许的推理画布上限依据实测的 3840×2176。原直连按秒计费和默认规格保留。Go 路由、插件、中间件测试和 Python 真实媒体测试通过，Linux 与 Windows 构建通过。公网验收记录见 [部署说明](deploy/minimax-h3/README.md)。

另外，VantixCloud 可用方舟格式调用 H3。用现有 H3 凭证在根路径 `/api/v3/contents/generations/tasks` 提交 `MiniMax-H3` 文生视频，并从同一路径按任务 ID 查询有声 MP4。支持范围与验收见 [部署说明](deploy/minimax-h3/README.md)。

## 🌟 Star History

<div align="center">

[![Star History Chart](https://api.star-history.com/svg?repos=Calcium-Ion/new-api&type=Date)](https://star-history.com/#Calcium-Ion/new-api&Date)

</div>

---

<div align="center">

### 💖 Thank you for using New API

If this project is helpful to you, welcome to give us a ⭐️ Star！

**[Official Documentation](https://docs.newapi.ai/en/docs)** • **[Issue Feedback](https://github.com/Calcium-Ion/new-api/issues)** • **[Latest Release](https://github.com/Calcium-Ion/new-api/releases)**

<sub>Built with ❤️ by QuantumNous</sub>

</div>


## Seedance 2.5 兼容试点

本仓库的 SurVideo 入口提供 Seedance 常规版任务地址 `/survideo/api/v3/contents/generations/tasks`。试点启动时需要设置 `SURVIDEO_PILOT_URL`（SurVideo 本机 HTTP origin）、`SURVIDEO_PILOT_CHANNEL_ID`（启用且允许 Seedance 模型的渠道）、`SURVIDEO_PILOT_USER_IDS`（用逗号分隔的测试用户 ID）和 `SURVIDEO_PILOT_GATEWAY_KEY`（与 SurVideo 专用网关密钥相同）。SurVideo 的 `-public-url` 应设置为 `https://llm.surdata.io/survideo`。未设置试点地址时入口不注册。

- 宿主转发任务提交、查询、列表、取消或删除以及按链接下载。回调由 SurVideo 投递，使用与各任务接口相同的 ID。
- 素材导入、导出和删除通过同一试点渠道的 /survideo/assets 转发。宿主使用已鉴权账号的 ID，SurVideo 按账号限制素材读取和生成引用。路由回归覆盖正常转发、匿名拒绝与渠道拒绝，已编译 Linux 可执行文件。NewAPI 与 SurVideo 已用独立进程和临时数据库验证导入、跨账号限制、引用和删除。试点已部署 NewAPI 12451f1。公网确认素材导入、导出、匿名与跨账号拒绝，以及授权账号提交素材引用任务。真实出片正在验收。
- 已编译 Linux 版 NewAPI。使用临时 SQLite、独立进程和模拟生成后端，验证了提交、查询、筛选列表、取消排队任务、删除、两用户隔离、Draft ID 复用、MP4/JPEG 和 Range 下载。路由测试另覆盖缺少凭证、模型权限及 HEAD。
- 公网隔离试点已部署至 llm.surdata.io。两个普通测试账号已实际通过鉴权、任务归属隔离、提交、查询、列表、取消、删除、下载和官方 Python SDK 的真实 H3 测试。已验证 720p 文生视频、480p Draft、首尾帧、单原片编辑以及基本图音频参考。两个试点用户的模型列表只显示 Seedance 2.5。完整推理矩阵和账务仍待验收。

### Seedance 2.5 公网回调验收

NewAPI 公开试点已用隔离账号提交真实任务，收到排队、运行、成功及失败的 HTTPS 回调。成功回调首次返回 HTTP 503 后重投，事件 ID 保持一致，接收端返回 204。成功和失败回调正文均与所属账号的任务查询结果一致。

路由测试通过，Linux 可执行文件已编译并部署。回调验收用的一次性转发由独立环境配置启用，确认后已撤销配置并停止接收器。关停后再次验证匿名请求拒绝、所属账号列表和查询成功、其他测试账号查询返回 404。独立超时探针用回环接口和延时模拟后端提交任务，真实计时 3600 秒后通过公网 HTTPS 收到 expired，正文与任务查询一致，临时接收入口已清理。另一个公网失败事件在接收端持续返回 HTTP 401 时共投递三次。

### Seedance 2.5 凭证错误格式

SurVideo 试点任务路由的无效或缺失凭证返回 HTTP 401，正文为 Seedance 的 AuthenticationError、Unauthorized 及空的 param 字段，保留诊断请求 ID。NewAPI 的凭证校验、账号及渠道限制继续生效，其他路由沿用原有错误格式。路由和中间件测试已通过，Linux 可执行文件已编译，独立 SQLite 网关实测匿名与合成无效 Bearer 均返回相同的 Seedance 结构。超时探针清理后已上线 NewAPI 219b74e。公网复查缺失或无效凭证均返回 Seedance 格式的 HTTP 401，授权账号查询和列表通过，跨账号查询返回 HTTP 404。普通网关路由的错误格式和 AIComing 专用凭证的 MiniMax-H3 模型访问均已复核。

### SurVideo 两种视频协议

在 OpenAI Videos 标准入口、旧版视频提交入口及方舟视频任务入口，网关按模型名选择现有 MiniMax-H3 通道或隔离 Seedance 2.5 通道。Seedance 兼容通道继续检查原有用户白名单、模型权限及分组渠道，两个协议共用任务 ID，查询和媒体下载校验任务归属。原有 SurVideo 前缀仍可调用。本地模拟后端的六种模型与入口组合均通过创建、查询和下载，Linux 和 Windows 编译通过。已通过公网隔离账号验证两个模型在 OpenAI Videos 和方舟视频任务入口创建、查询及下载真实视频。AIComing 使用的旧提交路径也用方舟请求体成功生成 Seedance 2.5 视频。视频入口由独立网关实例接收，原实例继续执行后台任务，原 SurVideo 前缀及渠道权限继续生效。见 [实施计划](PLAN-survideo-dual-protocol.md)。

### 方舟视频根路径的鉴权错误

在方舟视频任务根路径创建或查询单条任务时，缺少有效凭证会返回 HTTP 401 和标准的 AuthenticationError。列表、删除以及 SurVideo 前缀使用相同错误结构。原生插件入口按方舟路径选择错误格式，在验证凭证时无需解析请求体。模型权限、账号归属和下载校验继续由原有鉴权和任务处理逻辑执行。路由、中间件和插件回归及 Linux、Windows 网关编译通过。公网根路径与 SurVideo 前缀的创建、查询、列表及删除都已通过缺失和无效凭证检查，OpenAI Videos 的鉴权错误格式也已复验。见 [实施计划](PLAN-survideo-dual-protocol.md)。

### 配置本地 Endpoint ID

通过 SURVIDEO_PILOT_ENDPOINT_IDS 登记逗号分隔的 Endpoint ID，并为 SurVideo 逐个设置相同的 -endpoint-id。登记 ID 接受方舟及 OpenAI 视频请求，沿用标准 Seedance 模型的渠道与凭证权限。按 Endpoint ID 筛选任务时，只返回以该 ID 提交且属于当前账号的任务。已通过 Linux、Windows 编译。两个测试 ID 通过隔离公网账号在方舟及 OpenAI Videos 入口真实出片、按 ID 筛选及下载。[实施计划](PLAN-survideo-dual-protocol.md)

### 已登记视频模型的权限拒绝

提交标准 Seedance 模型名或已登记的 Endpoint ID 时，网关先识别模型，再使用现有渠道、账户和模型权限。无权限的凭证在方舟视频入口得到 403 AccessDenied，在 OpenAI 视频入口得到 403 access_denied。历史任务的查询和下载仍受账号归属保护。路由全套回归、Linux 和 Windows 编译通过。切换后，公网 12 组拒绝检查及授权历史任务的查询、Range 下载和跨账号隔离复验通过。[实施计划](PLAN-survideo-dual-protocol.md)

### 方舟视频参数错误

方舟视频根路径对已授权的 Seedance 请求返回明确的同步参数错误。缺失 model 返回 MissingParameter。请求 JSON 不完整时返回 InvalidParameter。网关传给 SurVideo 的请求 ID 由网关生成，用于关联响应和日志。隔离环境已用官方 SDK 验证错误类型、字段名以及请求关联。两平台编译及路由回归通过。[实施计划](PLAN-survideo-dual-protocol.md)

## SurVideo 方舟提交恢复

NewAPI 内置方舟任务路径在完成原有鉴权后透传边缘提交标识。边缘服务可在中继恢复后查询下游受理状态，再判断是否补发。恢复服务及持久受理状态由 SurVideo 部署提供。
