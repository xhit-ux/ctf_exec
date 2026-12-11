# GitLab CI/CD

部署工具和配置选项见[生产部署](../docs/生产部署.md)和[Kubernetes 部署工具](ops/README.md)。

合并请求和默认分支按提交运行 lint 和测试。后端执行差异检查、变更 Go 文件的 `gofmt` 检查、`go vet` 和增量 `golangci-lint`，前端执行 ESLint、类型检查和生产构建。GitLab 收集代码质量、JUnit、Go JSON 日志和语句覆盖率文件。

受保护的默认分支通过 lint 和测试后，流水线提供两个独立的手动作业。

1. 点击 `image:build`。构建 Runner 使用服务器维护的 `ctf-exec/publisher:1`，从同一提交构建两份镜像，分别推送到 `$CTF_REGISTRY/ctf-exec/backend:$CI_COMMIT_SHA` 和 `$CTF_REGISTRY/ctf-exec/frontend:$CI_COMMIT_SHA`。构建日志和产物记录镜像摘要，`image:deploy` 继续等待手动触发。
2. 两份镜像已推送后，点击同一提交流水线上的 `image:deploy`。CD Runner 用完整的 `CI_COMMIT_SHA` 调用受保护的 production 变量 `CTF_DEPLOY_SCRIPT` 指定的脚本。脚本从镜像仓库读取两份摘要，任一查询失败便在修改 Deployment 前终止。
3. 部署脚本按摘要更新前后端 Deployment，继续使用已有挂载，等待就绪后检查 HTTPS 首页和注册提示 API。更新或检查失败时，脚本尝试恢复两个 Deployment 发布前的镜像摘要。重试部署可以继续使用已经推送的镜像。

两个手动作业共用 `ctf-exec-deploy` 资源组，避免读取镜像摘要时同一提交的镜像正在重新推送。

## 构建环境

- 工作站按 `ci/dependency-images.sh` 计算工具镜像标签。依赖清单或工具镜像定义变更后，在仓库根目录设置 `CTF_CI_REGISTRY`、`CTF_SYNC_HOST` 和 `CTF_REGISTRY_PUSH_USER`，运行 `bash ci/sync-images.sh`，通过标准输入传入推送密码。同步主机需要 Docker、镜像仓库 CA 和已验证的 SSH 主机密钥。
- 构建 Runner 预装发布工具镜像，并从镜像仓库获取 `ci-go`、`ci-node`、`docker-cli:28` 和 `nginx:stable-alpine`。Go 和 npm 使用工具镜像内的依赖缓存。
- Go 工具镜像内包含固定版本的 `golangci-lint`。工作站下载发布文件，Dockerfile 核对 SHA-256。后端检查和测试复用 Runner 的项目编译缓存 `/cache/ctf-exec-go`。集成测试使用项目内网 Registry 的 MySQL、Redis 和 RabbitMQ 镜像。GitLab 为每个测试作业准备独立网络，通过 `mysql-ci`、`redis-ci` 和 `rabbitmq-ci` 连通容器。
- GitLab 使用受保护的 `CTF_REGISTRY`、`CTF_REGISTRY_CA`、`CTF_REGISTRY_PUSH_USER` 和 `CTF_REGISTRY_PUSH_PASSWORD` 推送镜像。`CTF_REGISTRY_CA` 使用文件变量。
- CD Runner 使用专用系统账号。部署服务器的管理员维护脚本、K3s 清单、访问配置和凭据。CD 账号可以执行脚本和读取发布所需的凭据。
