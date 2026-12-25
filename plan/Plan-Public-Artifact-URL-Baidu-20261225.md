# 计划：对外暴露公网可下载的视频产物地址（百度词元所评测退回）

状态：待用户 review，未改任何代码、未部署、未重新提交。起草：2026-12-25 16:3x（北京时间）。

## 现象与定位（均已只读实测）
1. 百度新反馈：产物地址为 127.0.0.1，评测机无法访问。
2. 复现：`GET /v1/video/generations/{task_id}`（网关 127.0.0.1:13000）响应中 `data.result_url` 与 `data.data.task.content.url` 均为 `http://127.0.0.1:18249/artifacts/h3_…?expires=&sig=`。来源是 `plugins/tasks/hailuo/plugin.js` 第 901-902 行 `h3Result.url = h3Task.content.url`，原样存入 `tasks.private_data.result_url` 并经 `relay/relay_task.go` 返回。
3. `GET /v1/videos/{id}`（OpenAI 形态）不含任何 URL；`/v1/videos/{id}/content` 无 Bearer 公网返回 401（12-23 的失败原因，百度下载端不带鉴权）。
4. 已存在、已部署的免 Bearer 方案：`GET /v1/tasks/{id}/artifacts` 返回 `content_url = https://llm.surdata.io/v1/tasks/{id}/artifacts/video/content?access=<HMAC>`（`service/task_artifact_access.go`，按 task+artifact 绑定的长期能力链接，TaskPublicAddress 已配置为 https://llm.surdata.io）。网关本机无 Bearer 请求该链接：200，video/mp4，1,870,605 字节，7 ms。
5. 从本机（非机房）公网请求同一链接：HTTP 200、video/mp4、Content-Length 1,870,605，但首字节耗时 89 秒，90 秒内仅收到 122,450 字节（超时）。公网 `/api/status` 同期耗时 4.4 s。说明公网反代→GPU 中继链路当前很慢，此前 12-23 的“下载产物超时”很可能同因。

## 方案
A（代码，小改）：`/v1/video/generations/{id}` 与任务查询响应中，当 result_url 是本机/内网地址时，改写 `result_url` 与 `content.url` 为 `service.BuildTaskArtifactContentURL(task_id, "video")`（https 公网、免 Bearer）。不改库中原始值，不改 `/v1/videos/{id}` 的鉴权语义。补单测（含 127.0.0.1、私网 IP 被替换，公网 https 不动）。
B（运维，不改代码）：排查公网 Nginx(13007 视频专用中继)→GPU Chisel 的下载慢：看 Nginx proxy_buffering/超时、Chisel 带宽/并发、是否被评测并发拖慢。目标：自查 `curl -o a.mp4 -w '%{http_code} %{size_download}'` 在 10 秒内返回 200 + 完整字节。
C（交付）：A、B 验证通过后，用新评测任务取得 result_url，从非机房公网机器按百度要求自查，再向用户出示“供应商备注”草稿，经用户确认后才在 cysuo 重新提交。

## 风险与回滚
- A 仅改响应字段；回滚为回退该提交并重启 surdata-new-api（SurVideo 记账版本 `/mnt/sas-xfs/survideo-billing-20261223/new-api`，部署前先备份二进制）。
- 能力链接为长期有效且持有即可下载，范围仅限单个 task+video；如需有效期另议。
- 部署需重启网关，会短暂中断在途评测，建议在百度无评测任务时进行。

## 需要用户确认
1. 同意方案 A 的代码改动与部署时间窗；2. 同意先做 B 的只读排查，再决定是否改 Nginx/Chisel 配置；3. 备注草稿经你确认后再重新提交。
