# 后端集成测试

在仓库根目录运行 `python ci/integration/run.py`。需要 Python 3、项目 `go.mod` 要求的 Go 版本及 Docker Compose。

脚本为每次测试启动独立的 MySQL、Redis 和 RabbitMQ。MySQL 使用当前提交的 `db/final.sql` 初始化。三个服务均通过本机回环地址访问。测试退出时清理本次使用的容器、卷和网络。

GitLab 作业使用 `--gitlab`，服务由 Runner 创建到作业专属网络，MySQL 使用当前提交初始化。作业在容器内用 `socat` 将仅绑定回环地址的端口转发给这三个服务，测试继续使用回环地址。`--unit` 只执行无集成标签的 Go 测试。两个入口都输出包名、用例和耗时，并保留 JUnit、Go JSON 记录和语句覆盖率文件。GitLab 保存 `ci-reports/`，本地测试报告位于仓库的 `.cache/integration/`。

指定包和测试名称可以运行部分用例。

```text
python ci/integration/run.py -run TestPracticeSubmissionAwardsOnce -v ./internal/repository
python ci/integration/run.py -run TestTaskStatusRequiresActiveOwner -v ./internal/handler
```
