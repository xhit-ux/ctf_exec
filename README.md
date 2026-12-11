# CTF Exec

**面向练习、自办赛事和容器题交付的 CTF 平台。**

[生产部署](docs/生产部署.md) · [平台规范](docs/平台规范.md) · [Windows 本地开发](local-dev/README.md) · [题库查询 API](docs/题库查询.md)

> 项目仍在快速迭代。部署时选用已验收的提交，记录前后端产物版本和数据库迁移版本。

## 功能特性

| 使用者 | 可以完成的工作 |
| --- | --- |
| 选手 | 搜索公开题库、下载附件、用积分解锁提示、完成前置题、提交 Flag、查看个人记录和榜单 |
| 队伍与赛事组织者 | 组织个人赛或组队赛，配置公开或邀请制赛事、报名审核与名额，查看赛事提交记录和积分榜 |
| 出题人 | 分步编辑草稿、配置判题和容器环境、上传附件及镜像包，通过任务状态跟踪构建和发布 |
| 平台管理员 | 管理账号状态、站点设置和赛事权限，查看角色及赛事管理记录 |
| 运维人员 | 在目标节点准备中间件，用 `.env` 配置应用，启动前后端并验收容器题链路 |

## 架构

```mermaid
flowchart LR
    Browser[选手与管理员] -->|站点 HTTPS| Web[HTTPS 入口与 React 前端]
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
    Browser -->|Web 题 HTTPS| Ingress[集群 Ingress]
    Ingress --> Pod
    Browser -->|TCP 题 NodePort| Pod
```

后端调用 Docker 构建或导入题目镜像，由集群节点从题目镜像仓库拉取。前后端产物的构建和交付由部署方管理。资源分工和启动条件见[生产部署](docs/生产部署.md)。

## 优势与限制

| 优势 | 限制与运维成本 |
| --- | --- |
| 练习和赛事独立计分。赛事按已通过报名的名单归属成绩，组队赛保留已登记成员范围。 | 赛事规则和 API 仍在演进。联调与发布验收需要使用待发布版本，尤其要检查报名、计分和权限。 |
| Web 与 TCP 容器题共用异步实例流程。Kata 为题目 Pod 提供虚拟机级隔离。 | 容器题依赖可用的 Kata 节点、镜像仓库和网络入口。单节点故障会影响同节点上的服务。 |
| 后端按条件初始化数据库、平台管理员、任务队列、附件桶和题目镜像仓库。 | 部署方负责中间件服务、节点运行时、网络、证书和持久化。已有数据库按版本迁移。 |

## 启动与交付

- **生产部署**。在目标单节点或多节点准备中间件，填写 `.env`，启动后端完成自举并发布前端。见[生产部署](docs/生产部署.md)。
- **Windows 开发**。用 [`local-dev`](local-dev/README.md) 准备依赖，再分别启动 Go 后端和 Vite 前端。
- **出题、比赛与接口联调**。查看[平台规范](docs/平台规范.md)和[题库查询 API](docs/题库查询.md)。
- **数据库变更**。新库使用 `db/final.sql`，已有库按[版本化迁移说明](db/migrations/README.md)升级。

## 仓库索引

| 路径 | 内容 |
| --- | --- |
| [`frontend/`](frontend/) | React 18、TypeScript、Vite 页面与管理界面 |
| [`backend/`](backend/) | Go 1.26、Gin API、判题、实例任务和集群资源管理 |
| [`db/`](db/) | MySQL 建表 SQL、版本化迁移和本地测试数据入口 |
| [`ci/`](ci/README.md) | 项目维护者使用的 GitLab 流水线和[集成测试](ci/integration/README.md) |
| [`docs/`](docs/) | 使用、开发与运维文档 |
