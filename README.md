# CTF Exec

**面向练习、自办赛事和容器题交付的 CTF 平台。**

[内网交付与运维](docs/内网交付与运维.md) · [平台规范](docs/平台规范.md) · [Windows 本地开发](local-dev/README.md) · [题库查询 API](docs/题库查询.md)

> 项目仍在快速迭代。功能以 GitLab `main` 的代码为准。运维交接请记录已部署的提交 SHA、前后端镜像摘要和数据库迁移版本。

## 功能特性

| 使用者 | 可以完成的工作 |
| --- | --- |
| 选手 | 搜索公开题库、下载附件、用积分解锁提示、完成前置题、提交 Flag、查看个人记录和榜单 |
| 队伍与赛事组织者 | 组织个人赛或组队赛，配置公开或邀请制赛事、报名审核与名额，查看赛事提交记录和积分榜 |
| 出题人 | 分步编辑草稿、配置判题和容器环境、上传附件及镜像包，通过任务状态跟踪构建和发布 |
| 平台管理员 | 管理账号状态、站点设置和赛事权限，查看角色及赛事管理记录 |
| 运维人员 | 从受保护的 `main` 手动发布同一提交的前后端镜像，按摘要部署，检查入口与 API |

## 架构

```mermaid
flowchart LR
    Browser[选手与管理员] -->|HTTPS| Ingress[Traefik]
    Ingress --> Web[Nginx 与 React 前端]
    Web -->|API 静态文件 WebSocket| API[Go 与 Gin 后端]
    API --> MySQL[(MySQL 业务数据)]
    API --> Redis[(Redis 会话与缓存)]
    API --> MinIO[(MinIO 附件)]
    API --> Queue[RabbitMQ 实例任务]
    Queue --> Worker[后端实例 Worker]
    Worker --> K3s[K3s API]
    API --> Builder[Docker 题目构建]
    Builder --> Registry[题目镜像仓库]
    K3s --> Pod[Kata 题目 Pod]
    Registry -->|镜像拉取| Pod
    Ingress -->|Web 题| Pod
    Browser -->|TCP 题 NodePort| Pod
```

平台发布镜像与题目镜像分别存放。平台镜像由 GitLab 构建并由 CD 更新应用。题目镜像由后端触发 Docker 构建或导入，由集群节点拉取运行。内网节点分工和发布流程见[内网交付与运维](docs/内网交付与运维.md)。

## 优势与限制

| 优势 | 限制与运维成本 |
| --- | --- |
| 练习和赛事独立计分。赛事按已通过报名的名单归属成绩，组队赛保留已登记成员范围。 | 赛事规则和 API 仍在演进。联调与发布验收需要使用待发布版本，尤其要检查报名、计分和权限。 |
| Web 与 TCP 容器题共用异步实例流程。Kata 为题目 Pod 提供虚拟机级隔离。 | 容器题依赖可用的 Kata 节点、镜像仓库和网络入口。按已验收拓扑，Kata 集中在入口节点，节点故障会影响题目启动。 |
| 同一提交生成两份平台镜像，按摘要部署，发布脚本检查入口并在失败时尝试恢复原镜像。 | 部署清单、发布脚本和凭据由运维服务器管理。更换节点或恢复实例时需要同时接管这些材料和持久化数据。 |
| 仓库提供独立依赖容器运行的后端集成测试。 | GitLab 合并门禁主要执行 lint。容器链路、真实入口以及已有库升级需要额外验收。 |

## 启动与交付

- **已有内网环境**。用[运维速查](docs/内网交付与运维.md#已有环境快速发布)选定提交，启动手动发布并完成验收。
- **首次接手或恢复环境**。先核对[交接材料和启动顺序](docs/内网交付与运维.md#首次接手或恢复)，再按当前环境的管理清单执行。
- **Windows 开发**。用 [`local-dev`](local-dev/README.md) 准备依赖，再分别启动 Go 后端和 Vite 前端。
- **出题、比赛与接口联调**。查看[平台规范](docs/平台规范.md)和[题库查询 API](docs/题库查询.md)。
- **数据库变更**。新库使用 `db/final.sql`，已有库按[版本化迁移说明](db/migrations/README.md)升级。

## 仓库索引

| 路径 | 内容 |
| --- | --- |
| [`frontend/`](frontend/) | React 18、TypeScript、Vite 页面与管理界面 |
| [`backend/`](backend/) | Go 1.26、Gin API、判题、实例任务和集群资源管理 |
| [`db/`](db/) | MySQL 建表 SQL、版本化迁移和本地测试数据入口 |
| [`ci/`](ci/README.md) | GitLab 流水线、离线依赖镜像和[集成测试](ci/integration/README.md) |
| [`docs/`](docs/) | 使用、开发与运维文档 |
