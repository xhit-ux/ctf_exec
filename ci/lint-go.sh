set -eu
set -o pipefail

started_at=$(date +%s)
trap 'status=$?; if [ "$status" -ne 0 ]; then printf "[ERROR] 后端检查失败，退出码 %s，耗时 %s 秒。\n" "$status" "$(($(date +%s) - started_at))" >&2; fi' EXIT
base=${CI_MERGE_REQUEST_DIFF_BASE_SHA:-${CI_COMMIT_BEFORE_SHA:-}}
case "$base" in
    ''|0000000000000000000000000000000000000000) base=$(git rev-parse "$CI_COMMIT_SHA^") ;;
esac

printf '提交范围 %s → %s\n' "$base" "$CI_COMMIT_SHA"
printf '[INFO] [1/4] 检查 Git 差异中的空白错误。\n'
git diff --check "$base" "$CI_COMMIT_SHA"

printf '[INFO] [2/4] 检查变更 Go 文件的格式。\n'
unformatted=$(git diff -z --name-only --diff-filter=ACMRT "$base" "$CI_COMMIT_SHA" -- ':(glob)backend/**/*.go' | xargs -0 -r gofmt -l)
if [ -n "$unformatted" ]; then
    printf '以下文件未通过 gofmt 检查：\n%s\n' "$unformatted" >&2
    exit 1
fi

mkdir -p ci-reports
printf '[INFO] [3/4] 在 backend 执行 go vet，显示处理的包。\n'
cd backend
go vet -v ./...
printf '[INFO] [4/4] 执行 golangci-lint 增量检查。\n'
golangci-lint run --new-from-rev="$base"
printf '[OK] 后端检查通过，耗时 %s 秒。\n' "$(($(date +%s) - started_at))"
