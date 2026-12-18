# 双渠道试营业

## 生产参数

在本机使用 Git 忽略的 `.local/launch.env`，每行写 `字段名=值`，不加引号。不要在聊天、代码或 Actions 日志中提交凭据。

- `TOKENHUB_KEY` 需要具备混元生图、图生 3D 和任务查询权限。`SUPPORT_EMAIL` 会显示在商品页和小程序。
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
3. 隔离环境验签、回调重放、取消与退款。核对美国连续 48 州、中国大陆含运费报价和实际发货时效。完成授权样片的生成、切片、打印、物流、扫码和管理权转交，见[试产标准](../3d-plan.md)。确认两渠道审核与客服可用。
4. `python deploy/launch.py open` 同时开启两渠道。工作流成功后核对 `status`、网页价格、小程序金额和首单支付记录。每天按北京时间共享两个名额。未支付约 32 分钟后查单，确认关闭才释放。支付结果不明时人工对账。
5. `python deploy/launch.py pause` 暂停新订单，保留原凭据用于回调与查单。等待工作流完成再核实开关。涉及退款，先在原支付渠道操作并核账，再在后台登记。
