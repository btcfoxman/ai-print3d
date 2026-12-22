# 国内独立站优先开售

首批通过中文独立站与支付宝收银台试营业。国内小程序与美国独立站单独开关，三条渠道共享每日两个名额。

## 生产参数

在本机使用 Git 忽略的 `.local/launch.env`，每行写 `字段名=值`，不加引号。不要在聊天、代码或 Actions 日志中提交凭据。

- `AIID_KEY` 仅发送到 `https://api.aiid.edu.kg`，用于文本、图像、视频和 `sd3d-3.0` 建模。模型设置可切换前三项的服务商，建模固定走 AIID。管理端在「3D 建模」选择需要提交的视角，保存会核验模型权限。多视图需配置 S3 Center。旧版 `TOKENHUB_KEY` 仅供未结束的腾讯任务查询。`SUPPORT_EMAIL` 会显示在商品页和小程序。
- 从管理端「最近任务」进入「查看调用日志」，或打开「AI 调用日志」按订单搜索。先找到失败的步骤，再核对模型、参数摘要、HTTP 状态、错误说明和请求 ID。HTTP 200 也可能是上游任务失败或结果无法解析。旧版仅保存状态码，不能据此确定具体参数错误。不要直接重提客户照片，重试可能产生费用。
- 调用日志仅管理员可读，保留 30 天。日志不记录请求正文、图片、凭据或签名链接。任务列表单独保留失败摘要。
- `IAPI_BASE_URL` 默认使用 `https://iapi.si/v1`。后台变更接口地址需重新输入密钥，验证模型后保存。`IAPI_KEY` 用于旧任务和手动回退。选择 AIID 后验证并切换，新任务使用新账号，旧任务仍由原服务商查询。也可在管理后台的“AI 模型设置”中填入密钥并验证保存。后台密钥优先，以管理令牌派生的密钥加密。轮换 `ADMIN_TOKEN` 后须重新填写后台密钥。检查模型权限只读取模型列表，实际生成需单独验证和计费。
- `ALIPAY_BASE_URL` 填写外部支付网关 HTTPS 根地址，`ALIPAY_APP_ID`、`ALIPAY_SECRET` 填写已授权 Print3D 的收银台应用参数。网关直接返回 checkoutUrl 时可留空 `ALIPAY_CHECKOUT_URL`，否则可填写托管收银台地址。请勿填支付宝开放平台的密钥。
- 回调地址为 `POST https://3d.kuaxixing.com/api/v1/payments/webhooks/alipay`，浏览器返回 `https://3d.kuaxixing.com/orders/<id>?from=alipay`。在网关核准这两个地址，确认支持实物订单。服务端按 89.00 元签名创建订单，收件信息只保存在订单系统。通过订单查询接口核对金额及网关单号，浏览器返回不能证明付款。
- 访问 [国内站](https://3d.kuaxixing.com/?lang=zh)，在隔离环境验证付款回跳、重复回调、手动查单、退款和真实授权样片。未付订单由渠道确认失败或关闭后释放名额。收银台未提供主动关单时，不按本机时间判定失败。下单前须注册并登录，付款后可跨设备登录“我的订单”继续定制。

## 客服手动补单

1. 核对实际到账金额与订单全额一致，提醒顾客不要继续支付已打开的支付宝收银台。
2. 在生产后台的“订单与履约”按订单号或收银台单号搜索。在有关联收银台单号的支付宝待付款或已关闭订单旁点击“手动补单”，填写 1–200 字备注，点击“确认收款并补单”。备注仅后台可见，请勿写入账号、密钥等敏感信息。
3. 系统再次查单，支付宝已付款就按线上记录入账。查单失败或信息不符时不补录。已关闭订单补单时重新占用当天名额，并由顾客在原订单补填已清除的收件地址。补单成功后顾客登录下单账号后通过“我的订单”继续定制。原收银台链接可能仍有效。
4. 如果后台提示重复收款，先核实两笔流水再处理退款。系统只记录告警，不自动退款或生成第二笔生产任务。

## 后续渠道

以下凭据仅在启用对应渠道时需要。使用 `--channels alipay cn us` 选择全部渠道，`cn` 表示微信小程序，`us` 表示 Stripe。每次 stage 或 open 指定完整渠道列表。

- `STRIPE_SECRET` 使用正式商户密钥。`STRIPE_WEBHOOK` 使用该商户在 `https://3d.kuaxixing.com/api/v1/payments/webhooks/stripe` 的端点签名密钥。订阅 `checkout.session.completed` 与 `checkout.session.expired`。支付方式限定银行卡，金额 4999 美分。参考 [Stripe Checkout](https://docs.stripe.com/api/checkout/sessions/create)。
- `WX_APPID`、`WX_SECRET` 使用正式小程序配置。`WX_MCHID`、`WX_SERIAL`、`WX_PUBLIC_ID`、`WX_V3` 分别填写已绑定商户号、商户证书序列号、微信支付公钥 ID 与 API v3 密钥。`WX_KEY_PATH`、`WX_PUBLIC_PATH` 填写本机商户私钥、微信支付公钥的 PEM 绝对路径。
- 在微信开发者工具配置同一 AppID、业务域名与隐私声明，构建 npm，真机验收后提交审核。按[微信支付指引](https://pay.wechatpay.cn/doc/v3/merchant/4012791911)确认发货管理要求，目前后台发货只登记内部物流单号。小程序发布独立于服务器发布。

## 主机访问日志

当前旧版站点使用默认 Nginx 格式，可能记录临时素材签名和扫码链接。已将仅保留时间、方法、状态、字节数与耗时的配置放在服务器 tls 目录。由主机管理员在服务器执行以下命令。校验失败时停止，保留原配置。

```bash
sudo bash <<'NGINX'
set -eu
site=/etc/nginx/conf.d/3d.kuaxixing.com.conf
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
cp /data/docker/ai-print3d/tls/3d.kuaxixing.com.safe.conf "$tmp"
echo "7237f19ee7a5a35949ea11f95fc11f5c62b7ce801b48f3da2249139cac83d348  $tmp" | sha256sum -c -
echo "b199736d54bf1bab93152d07f8b4e006f31fcc3b744113137622410f26920952  $site" | sha256sum -c -
cp -p "$site" "$site.before-launch"
install -m 644 "$tmp" "$site"
if ! nginx -t || ! systemctl reload nginx; then
  cp -p "$site.before-launch" "$site"
  nginx -t && systemctl reload nginx
  exit 1
fi
NGINX
```

## 操作与验收

在仓库根目录运行命令。`stage`、`open` 和 `pause` 会备份服务器环境文件，通过 SSH 标准输入更新配置，并触发 GitHub Actions 重新部署当前 SHA 的镜像。若工作流未启动，先检查线上状态和 GitHub 权限，配置文件可能已经更新。应用回滚不会恢复环境变量。

1. `python deploy/launch.py check` 只检查本地参数。`python deploy/launch.py status` 只读线上开关、缺项和当日剩余名额。
2. `python deploy/launch.py stage` 配置正式凭据并保持预约。工作流成功后再次检查 `status`。配置齐全不代表商户或 AI 已通过联调。
3. 隔离环境验签、回调重放、取消与退款。核对中国大陆含运费报价和发货时效。完成授权样片的生成、切片、打印、物流、扫码和管理权转交，见[试产标准](../3d-plan.md)。确认支付宝商户、建模和客服可用。
4. `python deploy/launch.py open` 默认仅开启支付宝。工作流成功后核对 `status`、网页价格和首单支付记录。每天按北京时间共享两个名额。支付结果不明时人工对账。
5. `python deploy/launch.py pause` 暂停新订单，保留原凭据用于回调与查单。等待工作流完成再核实开关。涉及退款，先在原支付渠道操作并核账，再在后台登记。
