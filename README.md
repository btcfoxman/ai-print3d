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

每张新彩图通过构图检查后，系统会自动用管理端配置的图像模型再生成一张白模，额外计一次生图费用。白模任务只发送含底座的正方形彩图，不再上传顾客原照片。结果按彩图版本保存，滑杆和下载只读取已保存的文件，不扣造型重绘次数。以彩图确认人物和姿态，AI 白模可能有局部偏差。

生产人员请参阅 [X2D 生产与重做](docs/production-sop.md)和 [Windows 工作站安装](docs/workstation.md)。精修、切片分别审核，现场操作打印机。

旧订单可点击“生成白模”。若进度接口返回 `HTTP 200` 和 `The task failed.`，系统会向 IAPI 只读查询同一任务的失败原因。旧任务可从管理端“AI 任务”详情点击“查询上游原因”。仅记录明确识别的内容拦截类别，未确认时保留通用错误。审核失败请先核对提示词和参考图，避免原样重试。失败时先在管理端查看“白模”和“白模进度”日志，核实上游状态后再点击“重试白模”，手动重试可能再次计费。白模失败不改变订单状态或建模输入。

## 验证

在 `server` 下运行 `go test ./...` 和 `go vet ./...`。设置指向一次性空库的 `TEST_DATABASE_URL` 可运行交易与生产集成测试。测试会创建表及模拟订单，切勿指向线上库。GitHub Actions 默认使用独立的 PostgreSQL 服务。

前端在各目录运行 `npm ci`、`npm run build`。小程序须另用开发者工具预览与真机测试。生产工具使用 `edge-agent/requirements.txt` 中的独立 Python 环境。

## 开售限制

默认只接受邮箱登记。生产密钥通过服务器配置，禁止在代码、截图或构建日志中输出。首批独立站通过支付宝收银台销售，默认开售命令只开启该渠道。微信小程序和美国独立站另行验收及启用。
