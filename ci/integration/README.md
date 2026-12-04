# 后端集成测试

在仓库根目录运行 `python ci/integration/run.py`。需要 Python 3、项目 `go.mod` 要求的 Go 版本及 Docker Compose。

脚本为每次测试启动独立的 MySQL、Redis 和 RabbitMQ。MySQL 使用当前提交的 `db/final.sql` 初始化。三个服务均通过本机回环地址访问。测试退出时清理本次使用的容器、卷和网络。

指定包和测试名称可以运行部分用例。

```text
python ci/integration/run.py -run TestPracticeSubmissionAwardsOnce -v ./internal/repository
python ci/integration/run.py -run TestTaskStatusRequiresActiveOwner -v ./internal/handler
```
