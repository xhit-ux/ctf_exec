# 内网部署配置

以 `02.md` 第 8 节为准。后端 `.env` 由内网环境提供。默认命名空间为 `ctf-exec`，MySQL 使用 `mysql.ctf-exec.svc.cluster.local:3306`，Redis 使用 `redis.ctf-exec.svc.cluster.local:6379`，RabbitMQ 使用 `rabbitmq.ctf-exec.svc.cluster.local:5672`，MinIO 使用 `minio.ctf-exec.svc.cluster.local:9000`。数据库密码和其他敏感值继续由 `ctf-exec-secrets` 提供。

部署支持 `CTF_ENV_FILE` 指定后端 `.env` 路径。进程已有的环境变量优先，环境文件供运行时配置使用。从旧部署迁移时，使用非敏感 ConfigMap 的 JSON 副本生成 `.env`，并移除旧的 ConfigMap 环境注入。

在运行前后端的应用节点准备受控目录，例如 `/etc/ctf-exec/runtime`，以及以下子目录。

- `backend/` 存放 `.env`。
- `nginx/` 存放 `default.conf`。可使用本目录的 [nginx.conf](nginx.conf)，其中配置了 API、WebSocket、静态文件代理和前端运行配置路径。
- `frontend/` 存放 `runtime-config.js`。文件只包含公开参数，例如 `window.ctfRuntimeConfig = { VITE_WS_DEBUG: 'false' }`。

```nginx
location = /runtime-config.js {
    alias /etc/ctf-exec/frontend/runtime-config.js;
    add_header Cache-Control "no-store";
}
```

用相应权限运行 `python3 ci/ops/runtime-mounts.py --directory /etc/ctf-exec/runtime --configmap /path/to/ctf-exec-config.json` 预检。可用 `--kubeconfig` 指定有权更新前后端 Deployment 的访问配置。加 `--apply` 更新挂载。脚本保留 Deployment 的现有镜像、节点约束和数据卷。修改文件后滚动重启对应 Deployment。

后端目录默认挂载到内网镜像的工作目录 `/app/backend`，使从工作目录读取 `.env` 的旧版镜像也能继续使用。镜像支持 `CTF_ENV_FILE` 时，可用 `--backend-container-directory` 指定另一个专用目录。
