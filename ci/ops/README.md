# Kubernetes 部署工具

## 准备中间件

由集群管理员在运维终端运行。K3s 的 Agent 使用显式配置加入控制平面。命令需要 Python 3、PyYAML 和 kubectl。

`python3 ci/ops/topology.py --context "$CTF_CONTEXT"` 读取 Kubernetes 节点状态。1 台 Ready 且可调度的节点使用 Single，2 台使用 Multi，至少 3 台使用 Cluster。默认优先选择具有 `ctf-exec.io/node-purpose=infra` 标签的节点作为中间件节点，更换节点可指定 `--infra-node`。Single 使用同一节点运行应用和中间件。Multi 和 Cluster 在其余节点中选择应用节点，并在该节点准备前后端配置目录及应用所需的 Docker socket。

Single 和 Multi 默认使用 [ctf-exec-local](local-storageclass.yaml)。Cluster 启用 Longhorn 后使用 [ctf-longhorn](longhorn-storageclass.yaml)，每个卷使用三个副本。显式传入 `--storage-class` 时使用指定的 StorageClass。将选定的 StorageClass 应用到目标集群。

先在目标命名空间准备 `ctf-exec-config`、`ctf-exec-secrets`、`ctf-exec-mysql-root` 和 `ctf-exec-image-pull`。以 `--apply-data` 应用中间件，为每项服务提供固定摘要，例如 `--image mysql="$CTF_MYSQL_IMAGE"`、`--image redis="$CTF_REDIS_IMAGE"`、`--image rabbitmq="$CTF_RABBITMQ_IMAGE"` 和 `--image minio="$CTF_MINIO_IMAGE"`。提供 `--minio-endpoint` 时，使用该地址并省略 MinIO 镜像参数。留空则创建本命名空间的 MinIO。命令会预检 Kubernetes 资源，应用完成后等待 StatefulSet 就绪。

新 MySQL 卷先执行 `db/final.sql`，再执行 `db/seed/` 中按文件名排序的 SQL。内网测试可加 `--test-seed` 写入站点设置。重复执行会复用已有卷。初始化脚本由 MySQL 在数据目录为空时执行。

修改现有部署的 StorageClass 时，先为目标类创建新卷，在独立命名空间验收初始数据或备份恢复。切换期间停止写入。将需要保留的文件和对象复制到对应新卷，校验后切换 StatefulSet。确认新卷可用后，再按工单记录旧 StatefulSet、PVC 和 PV 的名称及归属，清理已被替换的项目资源。应用静态文件卷也按同样顺序迁移。

镜像仓库使用在发布节点、后端 Docker 和工作节点均可访问的地址。日常更新镜像使用 GitLab 的两个手动作业。

## 配置目录和附件存储

后端 `.env` 由部署环境提供。用目标集群的 Service DNS 和端口填写中间件地址。数据库密码和其他敏感值由应用 Secret 提供。

部署支持 `CTF_ENV_FILE` 指定后端 `.env` 路径。进程已有的环境变量优先，环境文件供运行时配置使用。从旧部署迁移时，使用非敏感 ConfigMap 的 JSON 副本生成 `.env`，并移除旧的 ConfigMap 环境注入。

在运行前后端的应用节点准备受控目录 `$CTF_RUNTIME_DIR`，以及以下子目录。

- `backend/` 存放 `.env`。
- `nginx/` 存放 `default.conf`。可使用本目录的 [nginx.conf](nginx.conf)，其中配置了 API、WebSocket、静态文件代理和前端运行配置路径。
- `frontend/` 存放 `runtime-config.js`。文件只包含公开参数，例如 `window.ctfRuntimeConfig = { VITE_WS_DEBUG: 'false' }`。

```nginx
location = /runtime-config.js {
    alias /etc/ctf-exec/frontend/runtime-config.js;
    add_header Cache-Control "no-store";
}
```

用相应权限运行 `python3 ci/ops/runtime-mounts.py --directory "$CTF_RUNTIME_DIR" --configmap "$CTF_CONFIGMAP_JSON"` 预检。可用 `--kubeconfig` 指定有权更新前后端 Deployment 的访问配置。加 `--apply` 更新挂载。脚本保留 Deployment 的现有镜像、节点约束和数据卷。修改文件后滚动重启对应 Deployment。

后端目录默认挂载到内网镜像的工作目录 `/app/backend`，使从工作目录读取 `.env` 的旧版镜像也能继续使用。镜像支持 `CTF_ENV_FILE` 时，可用 `--backend-container-directory` 指定另一个专用目录。

新建 `.env` 可用 `--storage minio` 或 `--storage filesystem` 选择附件存储，并以 `--minio-endpoint` 设置现有服务地址。已有 `.env` 在受控目录中直接修改。使用文件存储时将 `STATIC_PATH` 指向已挂载的可写应用数据目录。

切换附件存储前停止附件写入，导出 `attachments` 的 `id`、`bucket_name`、`object_key`、`file_size` 和 `sha256`。文件存储记录的 `bucket_name` 为 `local`，路径为 `static/attachments/<分类>/<名称>`，文件实际位于 `STATIC_PATH/attachments/<分类>/<名称>`。MinIO 记录通过对应分类的附件桶读取，实际对象名为 `object_key` 中分类之后的部分。按记录复制附件并核对大小及 SHA-256 后，在数据库事务中更新对应记录的 `bucket_name` 和 `object_key`。重启后使用原下载入口抽查文件并核对 SHA-256，随后清理确认无用的旧副本。
