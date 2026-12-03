# ctf_exec 内网部署

98 提供 K3s API `6443` 和 Traefik `80/443`。124 的 `ctf-exec-ci` 节点承担 CI 和 `5443` HTTPS 镜像仓库。140 的 `ctf-exec-app` 节点运行应用和数据服务，并执行 GitLab CD。140 需要节点标签 `ctf-exec.io/node-purpose=application`，清单允许该节点的 `ctf-exec.io/dedicated=application:NoSchedule` taint。

## 首次部署

1. 核对三台节点均为 `Ready`。配置 124 HTTPS 镜像仓库的 CA，在业务节点验证真实 Pod 可以按摘要拉取镜像。140 的 containerd 同时需要已有 `local-path` provisioner 使用的 helper 镜像。
2. 使用集群管理身份应用 `foundation.yaml`。在 `ctf-exec` 命名空间准备 `ctf-exec-image-pull`、`ctf-exec-mysql-root`、`ctf-exec-config`、`ctf-exec-secrets` 和装有 `ca.crt` 的 `ctf-exec-registry-ca`。通过根目录 `db/final.sql` 创建 `ctf-exec-mysql-schema` ConfigMap，键名为 `01-ctf-exec.sql`。MySQL 首次启动时加载此文件。
3. 应用 `data.yaml`，检查 `mysql`、`redis`、`rabbitmq`、`minio` StatefulSet 均就绪，PVC 已绑定至 `ctf-exec-app`。`ctf-exec-local` 使用 `Retain`。应用程序数据库账号使用 `ctf_exec`，MySQL root 凭据只给数据库容器。Redis 和 RabbitMQ 只通过集群内 Service 访问。MinIO 附件通过后端 API 交付给浏览器。
4. 在 124 用同一个 GitLab 提交构建 `deployments/backend.Dockerfile` 和 `deployments/frontend.Dockerfile`，上传 `ctf-exec/backend` 和 `ctf-exec/frontend` 并记录摘要。调用 `python deployments/k3s/render-app.py --backend-image "$BACKEND_IMAGE" --frontend-image "$FRONTEND_IMAGE"` 生成首次部署清单。使用 `kubectl apply --server-side` 应用生成的清单。此命令需要 PyYAML。
5. 让 `ctf-exec.lan` 指向 `192.168.132.98`。在应用命名空间创建 `ctf-exec-ingress-tls` TLS Secret，应用 `ingress.yaml`。通过信任该证书签发 CA 的客户端访问 `https://ctf-exec.lan`。前端 Service 监听 `80`，把 `/api/`、`/static/` 转发给后端 `8080`。验证首页和 `/api/auth/registration-hints`。
6. 给 140 的受保护 CD Runner 配置 `CTF_DEPLOY_KUBECONFIG` 文件变量、`CTF_DEPLOY_NAMESPACE=ctf-exec` 和 `CTF_DEPLOY_URL=https://ctf-exec.lan`。通过 `CTF_DEPLOY_CA` 文件变量提供平台 CA。验证该身份能读取和更新两个指定 Deployment，并检查跨命名空间写入被拒绝。随后从受保护的 `main` 手动触发发布。

## 从开发环境迁移配置

应用配置基线是当前开发工作区仓库根目录的实际 `.env`。按 GitLab Issue #4 的字段范围记录源字段、目标位置、转换和验收结果。使用受控输入生成 Secret，后端通过 `envFrom` 获取值。凭据、完整 `.env` 和 kubeconfig 均通过受控渠道交付。

- MySQL、Redis、RabbitMQ 和 MinIO 分别使用 `mysql:3306`、`redis:6379`、`rabbitmq:5672`、`minio:9000`。保留业务功能及限制。`KUBECONFIG_PATH` 移交给集群内 ServiceAccount 身份，`STATIC_PATH` 使用 `/app/static`，文件日志路径使用 `/var/log/ctf-exec`。
- HTTPS 入口要求 `SERVER_ALLOWED_ORIGINS=https://ctf-exec.lan`、`AUTH_COOKIE_SECURE=true` 和 `SERVER_PORT=8080`。前端保持同源访问。前端构建的公开变量由 `CTF_VITE_TURNSTILE_SITE_KEY`、`CTF_VITE_WS_DEBUG` 提供。`CTF_VITE_WS_DEBUG` 为 `true` 时才传入构建。
- 平台发布镜像从 `192.168.132.124:5443` 读取。题目镜像使用 `REGISTRY_EXTERNAL=true`、`REGISTRY_HOST=192.168.132.124:5444`、`REGISTRY_SCHEME=https` 和独立的读写凭据。后端连接 140 的 rootless Docker Unix socket，Docker 服务应在应用启动前就绪。容器题运行节点 `dell` 使用 `kata.yaml` 和 `local-dev/config-v3.toml.tmpl` 定义的 Kata handler。按 Issue #4 验收题目运行身份、只读拉取和入口后开放容器题。
- 容器题使用 `NAMESPACE_PREFIX=ctf-exec-challenge`、`KATA_RUNTIME_CLASS=kata` 和 `INGRESS_DOMAIN_TEMPLATE={id}.chal.ctf-exec.lan`。在 `dell` 为 `5444` 配置只读拉取身份，应用 `challenge-access.yaml` 并验证业务身份的请求受准入规则约束。验证 `*.chal.ctf-exec.lan` 的解析与 98 的 NodePort 路由。
- 修改以环境变量注入的 ConfigMap 或 Secret 后，需要重新创建引用该配置的 Pod。数据凭据变更要同时更新对应服务中的实际账号。StatefulSet 内的初始密码环境变量只负责初始化空数据卷。

## 持久化数据

卷随 `ctf-exec-app` 节点保存。备份路径由 140 的持久卷绑定记录确定。使用 MySQL 逻辑备份，使用各服务支持的导出或一致性快照备份 Redis、RabbitMQ 和 MinIO，同时保存应用文件卷和 K3s 数据库备份。恢复验收应在独立目录和命名空间中执行，并核对数据库记录、队列、对象与静态资源内容。
