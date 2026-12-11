# GitLab CI/CD

本文供项目维护者管理仓库的 GitLab 流水线。部署方按自己的方式交付应用，环境配置与验收见[生产部署](../docs/生产部署.md)。

合并请求和默认分支按提交运行 lint。后端执行差异检查、变更 Go 文件的 `gofmt` 检查和 `go vet`，前端执行 ESLint。

受保护的默认分支通过 lint 后，可以手动运行 `deploy`。发布流程如下。

1. 构建 Runner 从同一提交分别构建前后端镜像。两个构建任务使用服务器维护的 `ctf-exec/publisher:1` 镜像，其中包含 Kaniko、两份 Dockerfile 和前端 Nginx 配置。
2. 两个任务将镜像分别推送到 `$CTF_REGISTRY/ctf-exec/backend:$CI_COMMIT_SHA` 和 `$CTF_REGISTRY/ctf-exec/frontend:$CI_COMMIT_SHA`。
3. 两份镜像均推送成功后，CD Runner 运行受保护的 production 变量 `CTF_DEPLOY_SCRIPT` 指定的本机脚本，唯一参数是完整的 `CI_COMMIT_SHA`。`ctf-exec-deploy` 串行执行发布。
4. 部署脚本从镜像仓库读取两个镜像摘要，更新 K3s 并等待两个 Deployment 就绪，随后检查前端首页和注册提示 API。更新或检查失败时，脚本尝试恢复两个 Deployment 发布前的镜像摘要。

## 构建环境

- 工作站按 `ci/dependency-images.sh` 计算工具镜像标签。依赖清单或工具镜像定义变更后，在仓库根目录设置 `CTF_CI_REGISTRY`、`CTF_SYNC_HOST` 和 `CTF_REGISTRY_PUSH_USER`，运行 `bash ci/sync-images.sh`，通过标准输入传入推送密码。同步主机需要 Docker、镜像仓库 CA 和已验证的 SSH 主机密钥。
- 构建 Runner 预装发布工具镜像，并从镜像仓库获取 `ci-go`、`ci-node`、`docker-cli:28` 和 `nginx:stable-alpine`。Go 和 npm 使用工具镜像内的依赖缓存。
- GitLab 使用受保护的 `CTF_REGISTRY`、`CTF_REGISTRY_CA`、`CTF_REGISTRY_PUSH_USER` 和 `CTF_REGISTRY_PUSH_PASSWORD` 推送镜像。`CTF_REGISTRY_CA` 使用文件变量。
- CD Runner 使用专用系统账号。部署服务器的管理员维护脚本、K3s 清单、访问配置和凭据。CD 账号可以执行脚本和读取发布所需的凭据。
