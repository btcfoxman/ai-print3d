# 技术设计与联调

## 进程和持久化

Go API、Worker、Scheduler 和迁移任务共用一个镜像。PostgreSQL 保存订单、素材索引、空间、任务、审计事件和开售登记。订单变更在行锁内执行。部分唯一索引约束同类活跃任务和单机打印床。Worker 使用 `FOR UPDATE SKIP LOCKED` 领取任务，Redis 用于限流和变更广播。Socket.IO 路径为 `/ws/`，客户端收到 `updated` 后重新鉴权查单，接口不广播照片或收件信息。

## HTTP 行为

请求基址为 `/api/v1`。独立站使用邮箱或手机号与密码注册登录，服务端校验 30 天有效的 HttpOnly 会话。暂未接入短信或邮件验证，联系方式只作账号名。网页支付必须先登录，微信小程序通过服务端换取 OpenID 确定买家。小程序、已转交的空间、受保护视频播放和运维接口使用 Bearer 凭证。

|请求|作用|
|---|---|
|GET /catalog，POST /waitlist|查询开售状态，按邮箱去重登记|
|POST /auth/register、/auth/login、/auth/logout|注册和登录提交 login、password。退出使当前会话失效|
|GET /account|查询本人订单|
|GET 或 POST /admin/ai|查看配置，提交 base、text、image、video 和可选 key 验证模型权限。save 为 true 时保存|
|POST /orders|提交 `region` 为 us 或 cn。国内独立站指定 provider=alipay，delivery 包含 name、phone、state（如浙江）、city 和 street。小程序使用登录 code 和收件信息。美国传入 delivery 对象，包含 name、street、city、state 和 zip，限定连续 48 州。返回订单 id 和结账 URL。微信小程序返回订单凭证和支付参数|
|POST /orders/{id}/close-checkout|核对支付渠道后关闭未付订单。支付状态不确定时保留名额|
|POST /wechat/orders|使用新 wx.login code 查询本人订单，附带 id 时重置对应购买凭证，不改变受赠人权限|
|GET /admin/launch|管理员查看按渠道划分的配置缺项、开关和共享名额|
|POST /payments/webhooks/stripe、alipay 或 wechat|验签并核对渠道、金额、币种和交易号，首次成功创建空间|
|GET /orders/{id}|查询阶段、进度 progress、刻字、预览和追踪号。选图前 versions 按生成顺序返回各版彩图键、刻字、风格与白模状态|
|POST /uploads/{id}?kind=photo 或 memory|multipart 字段 file 上传单张图片。核验像素和容量，重新编码后返回 key|
|POST /orders/{id}/lettering|订单用户提交 engraving 查看浮雕字样 PNG，不写入订单、不调用生图。彩图和白模使用 `?view=color&art=1` 或 `?view=mono&art=1` 获取带字预览。|
|POST /orders/{id}/previews|携带 photos、style、engraving。成功绘图才计次|
|POST /orders/{id}/receive|购买人确认收货，仅允许 shipped 转为 received。进度进入 8/9|
|POST /orders/{id}/complete|购买人确认完成，仅允许 received 转为 completed。进度进入 9/9|
|POST /orders/{id}/confirm|携带 preview 选中图片键、latestPreview 页面最新图片键及 cameraConfirmed。原子锁定所选图、原照片、风格和刻字并提交建模。已锁定或页面过期时返回 409|
|POST /orders/{id}/cancel|确认前进入退款复核|
|GET /admin/ai/logs|仅管理员可查看近 30 天的调用。job 精确匹配任务编号，q 搜索订单、模型、请求 ID、状态码，failed=1 仅失败，page 从 0 开始，每页 25 条。|
|GET /admin/orders 或 waitlist|查看生产看板，导出登记|
|POST /orders/{id}/{action}|管理员执行审核、开打、完工、清床、质检绑码和发货|
|GET /spaces/{id}|取得草稿与发布版本|
|POST /spaces/{id}/{action}|支持 videos、publish、unpublish、transfer、revoke、accept|
|GET /v/{code}、POST /v/{code}/unlock|扫码读取状态。已加密时提交 6 位数字 password，凭短期票据访问已发布视频。连续输错 8 次暂停至本轮 5 分钟结束|
|POST /orders/{id}/space-password|仅购买人可设置 password 或传 disable=true 取消，修改后旧票据失效|
|POST /orders/{id}/delete-space|仅购买人传 confirm=DELETE 永久注销。清除空间素材、草稿、授权和任务，保留注销标记、二维码、历史计数和独立的生产订单|
|GET /downloads/{key}|仅管理人和管理员可下载空间照片、视频和离线 HTML。成功发送完整文件后计一次，预览和播放不计|
|GET 或 POST /admin/customers|后台按注册时间查询用户、订单数、有效空间和历史下载数。POST 支持 query 和从 0 开始的 page，每页 25 人|
|GET /files/{key} 或 /qr/{id}|按权限访问素材或下载贴片图|

## 生成与存储

[AIID](https://docs.aiid.edu.kg/llms.txt) 的 `/v1/chat/completions` 通过 `gpt-5.6-terra` 编写提示词和检查构图。`nano-banana-3` 通过 `POST /v1/responses` 异步生图，使用 `background=true`、`tools[].ratio` 和 15 分钟签名的 HTTPS 参考图。过期文件进入清理队列。IAPI 旧任务仍使用原配置与内嵌 JPEG。`/admin/ai?provider=aiid` 或 `provider=iapi` 可独立验证，保存时切换新任务的服务商。工作进程保存返回的 ID 后用 `GET /v1/responses/{id}` 查询进度，恢复时复用同一任务，避免长连接超时和重复提交。其他图像配置使用 `/v1/images/edits` 上传 JPEG。IAPI 图像插件拒绝 `response_format=b64_json`，仅接受 `url` 或省略该字段。服务端下载结果并校验，不向结果地址转发接口密钥。禁止将带签名的结果地址写入日志。管理员可以在「AI 任务」和「AI 调用日志」中按请求 ID 排查故障。预览成功才更新样稿和扣次。回忆视频可选 `aiIntro=true`，用 `omni-flash-1.2` 提交 `/v1/videos` 文字生成片头，保存任务编号后轮询，按订单复用生成结果。回忆照片只用于本地合成。

管理端「AI 设置」按环节编辑提示词、系统指令及素材处理参数。文本使用独立的 system 消息，图像和视频将指令放在提示词开头。变量预览只替换模板，不请求上游。首次执行时锁定模型和预设，自动重试与「订单步骤」中的手动重试复用该配置。只有管理员能查看任务配置和对应订单可访问的物料。历史任务缺失的提示词不从当前预设推算。片头文案仅在视频模板含 `{{description}}` 时生成。

建模使用独立 `AIID_KEY`。单图向 `/v3/generation/image-to-model` 提交 `input` 白模原图临时链接，支持 `sd3d-3.0`、`tripo-p2`、`tripo-v3.1` 和 `hyper-rodin-2.5`。Seed3D 多视图向 `/v3/generation/multiview-to-model` 提交 `inputs`，每项只含一个方向。依次取 `front/back/left/right/top/bottom`，跳过未选方向，正面固定使用买家确认版本的白模原图。每个模型独立保存 `geometry_quality`、`smoothness`、`texture`、`texture_quality`，默认分别为 `detailed`、`smooth`、`false`、`detailed`。纹理关闭时纹理精度不生效，其他能力由上游模型决定。确认时锁定建模参数和视角，按对应端点直接提交。不发送顾客肖像、提示词或空字段。保存任务编号，按[任务查询](https://docs.aiid.edu.kg/api-reference/en/tripo/task-status)读取 `data.status`。成功后从 `data.output.model_url` 下载 GLB，进度显示已生成、正在下载校验。文件通过完整性检查并保存后才进入待审核。

单轮下载总时限 12 分钟，单次请求最多 5 分钟。文件长度已知且有强 ETag 时，中断后最多续传两次，严格核对 ETag 和 Content-Range。无法安全续传时清理残片，按原任务编号重新查询下载地址。自动重试耗尽后，管理员可在「订单步骤」中手动恢复。下载日志记录耗时、接收字节数和请求次数，不记录签名地址。

管理端 `GET/POST /admin/model` 设置 `directions`，空数组代表单图。确认时锁定配置。多视图从同版白模生成一张 2 列 3 行的六宫格，上排正背、中排左右、下排顶底。六张切图统一入队，按方向写入 S3 Center 的 `ai-print3d/models/`，全部提交成功后再签发临时链接。正面切图仅供检查。白模失败先重试对应版本的白模，再重试建模。补图失败或比例异常会暂停，不自动重复付费。独立 FFmpeg 任务把 5–15 张照片合成为 1080×1920 静音短片。管理人主动发布前没有公开播放地址。

免费合成按上传顺序独立解码每张 JPEG。先将同一张照片缩小、柔焦、压暗作竖版背景，再等比放入完整前景。FFmpeg 在 1.5 倍分辨率画布上交替缓推和拉远，最大放大 6%，相邻镜头叠化 0.5 秒。每张净时长 5 秒，5–15 张对应 25–75 秒，另可选最多 5 秒的 AI 片头。输出 H.264、24 fps、yuv420p，启用 faststart。在 `server/` 下运行 `go test -run TestLocalMontage` 可在有 FFmpeg 的测试环境检查横竖图混排、顺序、帧数和叠化。

### 生成物与外链

生产环境启用 `REQUIRE_S3_CENTER=1`，配置 `S3_CENTER_API`、`S3_CENTER_TOKEN`、`S3_CENTER_BUCKET=assets`。令牌只放服务端，权限限定 `ai-print3d/` 前缀的上传、读取和删除。每个文件最多 256 MiB。顾客上传的订单原始照片沿用原存储策略。

管理员在订单步骤上传模型、精修文件或切片时，浏览器按 8 MiB 签名分片直传 S3C 上游。本站只签发分片请求、提交 ETag、核对大小并按范围读取格式校验所需数据。完成登记时再次检查订单版本和输入来源，成功后才作废后续步骤。失败或过期的上传由调度器清理。PC 节点也使用签名分片回传。

服务端生成的彩图、白模、六宫格、切图、AI 模型及空间素材进入转存队列。上传前持久化目的键和幂等信息，完成后核对已提交的对象和大小。调度器同时迁移已有磁盘生成物。确认远端大小和首字节范围读取后清除对应磁盘文件。转存失败保留暂存文件并重试。图像合成和 FFmpeg 按需使用临时文件，任务结束后释放。刻字预览按源图、人数、文字和版本复用云端成品。

用户、访客、管理端和工作站仍需通过对应授权。浏览器通过 `?external=1` 获取短时 GET 授权，直接访问上游。普通媒体请求在鉴权后跳转到外链。空间密码和注销影响后续签发，已发出的短时链接在过期或对象被删除前可能仍可用。下载次数统计主动获取下载链接的次数，预览和扫码播放不计入。不要记录或分享签名 URL。

所有上游桶须为本站允许 GET/HEAD 跨域读取，才能在浏览器内加载二进制模型和文本。跨域受限时可外链打开或下载。小程序发布前需将各上游对象主机列入下载域名白名单。不要向外部地址转发本站的登录凭据。

单文件上限 256 MiB。印制用肖像、确认稿、GLB 和旧 STL 独立存放，国内仍使用原有私有卷或 COS。

## 开售前验收

- 使用 Stripe 测试商户和微信测试订单核对回调、查单、取消、原路退款与对账，确认地址完整。现有后台退款按钮仅在渠道已实际退款后登记。
- 核验媒体地域、保留周期、管理权恢复、授权和商户协议。确认反代不会记录签名 URL。使用非真实客户数据完成一次素材清理和备份恢复演练。
- 确认真实 AIID 返回结构、存储域名、任务时长和账单。装载有授权的测试图，逐一核对预览、STL、实打及扫码。
- 小程序审核前保持微信下单关闭。独立站支付宝使用独立开关，开售步骤见 [launch.md](launch.md)。
