# Print3D

将照片定制为 1–6 人哑光白摆件，含共用刻字底座。7 人及以上先咨询。商品价格与尺寸统一维护在 `server/products.json`，价格单位为分，尺寸单位为毫米。购买者可以制作短片、发布到贴片指向的空间，再将管理权转交给收礼人。

- [产品方案和试产门槛](3d-plan.md)
- [技术设计与联调](docs/technical-design.md)
- [生产操作与异常处理](docs/production-sop.md)
- [生产发布和回滚](docs/DEPLOY.md)
- [开售配置和验收](docs/launch.md)

## 本地开发

使用 Go 1.26.2、Node 22、Docker Compose v2、PostgreSQL 16、Redis 7。仅开发机可以使用根目录的开发 Compose。生产机只接收 CI 镜像。

1. 复制 `.env.example` 为 `.env`，分别生成随机的 `POSTGRES_PASSWORD` 和 `ADMIN_TOKEN`。密码使用 64 位随机十六进制值。
2. 在开发机运行 `docker compose up --build`。通过 `http://localhost:18300/` 访问网站，后台路径为 `/admin/`。本地默认关闭收款。
3. 在 `apps/web` 或 `apps/admin` 运行 `npm ci` 和 `npm run dev` 调试界面。涉及同源 API 的验证使用开发网关。
4. 在 `apps/miniapp` 运行 `npm ci`，用微信开发者工具导入该目录，配置已认证 AppID，选择“工具 → 构建 npm”。生产请求、上传和下载域名均需配置 `https://3d.kuaxixing.com`。

## 白模预览

API 在鉴权后对生成的彩图估算深度，使用统一的哑光白材质渲染。彩图与白模共用轮廓、底座和背景。切换预览无需再次请求生图，也不消耗重绘次数。请使用包含 `/opt/relief` 的 API 镜像。构建时校验 Depth Anything V2 Small 的 ONNX 权重，运行时在容器内离线推理。模型来源和许可见 `server/relief/NOTICE`。

## 验证

在 `server` 下运行 `go test ./...` 和 `go vet ./...`。设置指向一次性空库的 `TEST_DATABASE_URL` 可运行交易与生产集成测试。测试会创建表及模拟订单，切勿指向线上库。GitHub Actions 默认使用独立的 PostgreSQL 服务。

前端在各目录运行 `npm ci`、`npm run build`。小程序须另用开发者工具预览与真机测试。生产工具使用 `edge-agent/requirements.txt` 中的独立 Python 环境。

## 开售限制

默认只接受邮箱登记。生产密钥通过服务器配置，禁止在代码、截图或构建日志中输出。首批独立站通过支付宝收银台销售，默认开售命令只开启该渠道。微信小程序和美国独立站另行验收及启用。
