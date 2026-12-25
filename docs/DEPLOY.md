# 发布与回滚

## 生产主机

仅由 GitHub Actions 运行生产构建、测试和镜像推送。SSH 用户 `print3ddeploy` 管理 `/data/docker/ai-print3d`。部署通过 GitHub production 环境使用项目独立的密钥。两把登录密钥均拥有该用户的 Docker 权限，按主机管理员级别保管。不要为任何服务挂载宿主机 Docker 套接字。

服务器保留 `.env`、生产 Compose、运行记录、PostgreSQL 备份、证书和数据卷。应用不依赖服务器上的源码。不要在该主机运行开发 Compose、镜像构建、依赖安装或前端编译。

## 首次配置

- GitHub Secrets 包含 `DEPLOY_HOST`、`DEPLOY_PORT`、`DEPLOY_SSH_KEY`、`DEPLOY_USER`、`DEPLOY_PATH`、`DEPLOY_KNOWN_HOSTS`、`DEPLOY_SERVICE`，以及 `TCR_REGISTRY`、`TCR_NAMESPACE`、`TCR_REPOSITORY`、`TCR_USERNAME`、`TCR_PASSWORD`。
- Workflow 手动选择 `dependencies_only` 镜像化 PostgreSQL 16 和 Redis 7。新版本应变更镜像后缀并测试持久化兼容性。
- 在主机创建模式 0600 的 `.env`。随机生成独立 `POSTGRES_PASSWORD` 和 `ADMIN_TOKEN`。不要把镜像选择变量写入此文件。切勿直接修改已初始化的数据库密码变量来尝试轮换数据库口令。
- 管理员核对 `deploy/install-nginx.sh` 与仓库版本一致后执行一次。所需文件包括独立站点配置、证书链和密钥，以及上游校验过的 lego Linux amd64 压缩包，均位于项目 `tls` 目录。已有同名配置若不匹配则停止。预置证书使用 DNS-01，后续 systemd 定时器使用 HTTP-01，无需主机持有 DNSPod 凭据。
- 只开放 Nginx 80/443 入口及受控 SSH。站点、API 和管理端容器分别绑定 127.0.0.1 上的 18300、18301、18302。数据库和 Redis 仅在 Compose 网络内可用。

## 发布

推送 main 后，先运行 Go 测试、PostgreSQL 集成测试、静态检查和小程序脚本校验。GitHub 托管 runner 构建三个 amd64 镜像并推送 GHCR，标签使用完整提交 SHA。TCR 镜像同步独立运行。部署优先拉取同 SHA 的 TCR 镜像，必要时改用 GHCR，逐一比对 GHCR 配置摘要和本地镜像 ID。SSH 主机密钥必须与已有可信指纹一致。

发布时保留上一个成功版本，优先备份已有数据库。迁移只允许向后兼容的增量变更。迁移完成后更新服务，检查本机 API 版本和数据库、Redis、网站、管理端的可用性。公网域名与微信回调还需在外网验证。

## 运维

```bash
cd /data/docker/ai-print3d
cat releases/current
docker ps --filter label=com.docker.compose.project=ai-print3d
curl -fsS http://127.0.0.1:18301/healthz
curl -fsS https://3d.kuaxixing.com/healthz
systemctl status print3d-renew.timer
```

切换版本时在 GitHub Actions 的生产工作流点击 Run workflow，保留 main，输入之前部署过的完整 `deploy_existing_sha`。工作流从该提交读取对应 Compose，并跳过构建。应用回滚不会自动反向迁移或删除数据库。首次部署无旧版本可恢复，此时先检查健康日志。备份和上传素材需另行安排异机备份和保留周期。禁止通过删除数据卷排查故障。

回调地址分别为 `https://3d.kuaxixing.com/api/v1/payments/webhooks/stripe` 与 `https://3d.kuaxixing.com/api/v1/payments/webhooks/wechat`。网站应用参数只保存在服务器环境配置。真实商户开通前保持预约模式。

## 大镜像传输恢复

若某个镜像未完成 TCR 同步，且主机直连 GHCR 超时，可复用已构建的同 SHA 镜像。以下步骤仅适用于已有生产发布记录和 `releases/<sha>.ids` 的版本。

1. 在 GitHub Actions 手动运行 `release-image.yml`，选择完整提交 SHA 和组件。Runner 从 GHCR 导出已构建的镜像、镜像 ID 和文件 SHA-256 至私有草稿 Release。
2. 在已授权的本机安装 Python requests、GitHub CLI 和 OpenSSH。执行 `python deploy/recover.py <sha> web`，组件也可选 api、admin。主机会比较直连和本机已配置的 10809 代理，选择可用且更快的线路。传输失败时切换一次并续传。脚本不打印临时签名地址或密钥。
3. 服务端校验归档 SHA-256 并导入镜像，核对镜像 ID。回到生产工作流，用 `deploy_existing_sha` 输入相同 SHA 后执行。发布仍由 Actions 完成。
4. 对没有代理且 SSH 吞吐正常的环境，亦可用 `stage-image.yml` 经 SSH 传输。同样要求主机重新验证镜像 ID。不要在服务器上重新构建。

## Windows 节点发布

修改节点、字体、商品参数或打包流程并推送 main 后，`workstation.yml` 使用运行编号生成 `1.0.N`。Windows 测试和免安装包自检通过后，发布作业下载该 EXE，在 runner 上用 production 环境的 `NODE_RELEASE_SIGNING_KEY`（Ed25519 PKCS#8 PEM）签名。私钥只保存在 GitHub Secrets，API 和节点仅内置公钥。不要直接换公钥，否则旧版无法验证新包。

`deploy/publish-workstation.sh` 通过已验证主机密钥的 SSH 请求 API 容器签发临时上传授权，工作流把 EXE 直传 S3C 并读回校验 SHA-256。通过后，容器将签名清单写入同一目录并校验签名，再登记 PostgreSQL 索引。`ai-print3d/node-versions/` 下只保留最近 5 版，淘汰版本的两个对象进入删除队列，失败自动重试。应用服务器不挂载安装包目录。原版节点按 Range 从 API 的无磁盘缓存兼容通道更新，新节点和管理端使用 S3C 临时外链。

仅管理员及配对节点可申请下载链接。Actions 临时构建产物不属于发布库。可重跑失败的发布作业，已发布版本不可覆盖。若固定版本即将移出，提前在系统配置选择新版本。回滚时应选择支持云端版本库的 API 镜像，切勿重新启用旧目录。

## S3C存储配置

管理员在「系统配置 → S3C存储配置」检查存储目录、已转存物料及待转存数量，测试读取权限，配置节点下载链接有效期或轮换访问令牌。端点、存储桶和项目路径沿用部署配置。保留 `S3_CENTER_API`、`S3_CENTER_BUCKET` 和 `S3_CENTER_TOKEN` 作为初始配置。轮换令牌前确认它仍有整个项目目录的上传、读取、删除权限。测试只检查已有对象的读取签名。管理端上传生产物料要求每个可能分配到的上游桶允许来源 `https://3d.kuaxixing.com` 的 PUT，请求头允许 `Content-Type` 和 `x-amz-meta-upload-id`，并暴露 `ETag`。保留 GET、HEAD 和 Range 预览规则。新增桶后验证浏览器预检、分片 PUT 和回执读取。后台保存的令牌使用管理密钥加密，切换 `ADMIN_TOKEN` 前须先在页面恢复有效的部署令牌。
