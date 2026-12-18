# 技术设计与联调

## 进程和持久化

Go API、Worker、Scheduler 和迁移任务共用一个镜像。PostgreSQL 保存订单、素材索引、空间、任务、审计事件和开售登记。订单变更在行锁内执行。部分唯一索引约束同类活跃任务和单机打印床。Worker 使用 `FOR UPDATE SKIP LOCKED` 领取任务，Redis 用于限流和变更广播。Socket.IO 路径为 `/ws/`，客户端收到 `updated` 后重新鉴权查单，接口不广播照片或收件信息。

## HTTP 行为

请求基址为 `/api/v1`。独立站使用邮箱或手机号与密码注册登录，服务端校验 30 天有效的 HttpOnly 会话。暂未接入短信或邮件验证，联系方式只作账号名。网页支付必须先登录，微信小程序通过服务端换取 OpenID 确定买家。仅小程序、已转交的空间和运维接口使用 Bearer 凭证。

|请求|作用|
|---|---|
|GET /catalog，POST /waitlist|查询开售状态，按邮箱去重登记|
|POST /auth/register、/auth/login、/auth/logout|注册和登录提交 login、password。退出使当前会话失效|
|GET /account、POST /account/claim|查询本人订单。历史网页订单用原浏览器 id 和 key 登录后一次性绑定，保持已转交的空间权限|
|GET 或 POST /admin/ai|查看配置，提交 text、image、video 和可选 key 验证模型权限。save 为 true 时保存|
|POST /orders|提交 `region` 为 us 或 cn。国内独立站指定 provider=alipay，delivery 包含 name、phone、state（如浙江）、city 和 street。小程序使用登录 code 和收件信息。美国传入 delivery 对象，包含 name、street、city、state 和 zip，限定连续 48 州。返回订单 id 和结账 URL。微信小程序返回订单凭证和支付参数|
|POST /orders/{id}/close-checkout|核对支付渠道后关闭未付订单。支付状态不确定时保留名额|
|POST /wechat/orders|使用新 wx.login code 查询本人订单，附带 id 时重置对应购买凭证，不改变受赠人权限|
|GET /admin/launch|管理员查看按渠道划分的配置缺项、开关和共享名额|
|POST /payments/webhooks/stripe、alipay 或 wechat|验签并核对渠道、金额、币种和交易号，首次成功创建空间|
|GET /orders/{id}|查询阶段、刻字、预览、追踪号|
|POST /uploads/{id}?kind=photo 或 memory|multipart 字段 file 上传单张图片。核验像素和容量，重新编码后返回 key|
|POST /orders/{id}/previews|携带 photos、style、engraving。成功绘图才计次|
|POST /orders/{id}/confirm|携带 preview 当前图片键，原子锁定版本并提交建模|
|POST /orders/{id}/cancel|确认前进入退款复核|
|GET /admin/orders 或 waitlist|查看生产看板，导出登记|
|POST /orders/{id}/{action}|管理员执行审核、开打、完工、清床、质检绑码和发货|
|GET /spaces/{id}|取得草稿与发布版本|
|POST /spaces/{id}/{action}|支持 videos、publish、unpublish、transfer、revoke、accept|
|GET /v/{code}|只返回已发布视频的临时观看地址|
|GET /files/{key} 或 /qr/{id}|按权限访问素材或下载贴片图|

## 生成与存储

[IAPI](https://docs.iapi.si/api-reference/cn/openapi.json) 的 `/v1/chat/completions` 通过 `gpt-5.6-terra` 编写提示词，`/v1/images/edits` 通过 `nano-banana-3` 接收授权肖像。预览成功才更新样稿和扣次。回忆视频可选 `aiIntro=true`，用 `omni-flash-1.2` 提交 `/v1/videos` 文字生成片头，保存任务编号后轮询，按订单复用生成结果。回忆照片只用于本地合成。

腾讯云 TokenHub 负责 [Hy3D 3.6](https://cloud.tencent.com/document/product/1823/141364)。图生 3D 使用已确认彩图、Geometry、50 万目标面数、STL 输出。先保存供应商任务 ID，恢复时沿用现有 ID。单色对比通过前端滤镜呈现。独立 FFmpeg 任务把 5–15 张照片合成为 1080×1920 静音短片。管理人主动发布前没有公开播放地址。

本地私有卷保存处理后的文件。配置 COS 后大陆订单同步至私有桶。配置 S3 Center 后美国订单通过控制 API 分配直传地址，Worker 或 API 服务将处理完成的文件直接发给上游，确认 committed 状态、对象名及大小。缓存丢失时重新申请签名读取。凭据只在服务端。此版不支持大于 256 MiB 的文件或原始浏览器直传。

## 开售前验收

- 使用 Stripe 测试商户和微信测试订单核对回调、查单、取消、原路退款与对账，确认地址完整。现有后台退款按钮仅在渠道已实际退款后登记。
- 核验媒体地域、保留周期、管理权恢复、授权和商户协议。确认反代不会记录签名 URL。使用非真实客户数据完成一次素材清理和备份恢复演练。
- 确认真实混元返回结构、存储域名、任务时长和账单。装载有授权的测试图，逐一核对预览、STL、实打及扫码。
- 小程序审核前保持微信下单关闭。独立站支付宝使用独立开关，开售步骤见 [launch.md](launch.md)。
