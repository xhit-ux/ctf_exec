# GitLab CI/CD

合并请求和默认分支按提交运行 lint。后端执行差异检查、变更 Go 文件的 `gofmt` 检查和 `go vet`，前端执行 ESLint。规则以提交所在的 GitLab 流水线为准。

仅受保护的默认分支显示手动 `deploy`。触发后预检 K3s 目标，由同一提交分别构建前后端镜像，推送到镜像仓库，按摘要更新两个 Deployment。`ctf-exec-deploy` 串行执行同一环境的发布。两个 Deployment 就绪后，检查前端首页和 `/api/auth/registration-hints`。更新、就绪检查或 HTTP 检查失败时，尝试恢复两个 Deployment 发布前的镜像摘要。

## Runner 和发布环境

- 工作站按 `ci/dependency-images.sh` 计算工具镜像标签，并用 `ci/sync-images.sh` 同步到内网。Go 模块清单、npm 锁文件或工具镜像定义有变更时，重新同步。工作站只在同步时需要访问公网。
- `ctf-exec-ci` Docker Runner 使用 `CTF_CI_REGISTRY` 拉取按摘要标识的 Go 和 Node 工具镜像，Registry 的只读凭据保存在 Runner 管理容器中。Runner 还预装 `alpine:3.22` 和 Kaniko。Go 和 npm 离线使用工具镜像内的依赖缓存。
- `ctf-exec-cd` Runner 使用专用系统账号运行 shell executor，处理受保护分支的部署预检和发布。发布作业从同一流水线获取发布脚本。该 Runner 需要 `kubectl`、`curl`、`python3` 以及访问目标 K3s API 和应用的网络权限。
- 私有仓库的 `ctf-exec/` 路径应提供按摘要标识的 `ci-go`、`ci-node`、`docker-cli:28` 和 `nginx:stable-alpine`。GitLab 使用受保护的 `CTF_REGISTRY`、`CTF_REGISTRY_CA`（文件变量）、`CTF_REGISTRY_PUSH_USER` 和 `CTF_REGISTRY_PUSH_PASSWORD`。
- 发布前配置受保护的 `CTF_DEPLOY_KUBECONFIG`（文件变量）、`CTF_DEPLOY_NAMESPACE` 和 `CTF_DEPLOY_URL`。部署身份应具备目标命名空间中两个 Deployment 的读取、更新及就绪检查权限。两个 Deployment 已运行的镜像应使用 `@sha256:` 引用。
- 目标环境需要 `ctf-exec-backend`、`ctf-exec-frontend` Deployment，容器名分别为 `backend`、`frontend`，并配置镜像拉取权限。前端通过名为 `ctf-exec-backend` 的 Service 访问后端 `8080` 端口，将 `/api/` 和 `/static/` 转发给该服务。后端的数据库、Redis、RabbitMQ、K3s 权限、持久化目录及题目镜像构建使用的 Docker 连接由部署环境提供。

在仓库根目录设置 `CTF_CI_REGISTRY`、`CTF_SYNC_HOST` 和 `CTF_REGISTRY_PUSH_USER` 后，运行 `bash ci/sync-images.sh`，通过标准输入传入推送密码。同步主机需要 Docker、仓库 CA 和已验证的 SSH 主机密钥。
