set -eu
set -o pipefail

base=${CI_MERGE_REQUEST_DIFF_BASE_SHA:-${CI_COMMIT_BEFORE_SHA:-}}
case "$base" in
    ''|0000000000000000000000000000000000000000) base=$(git rev-parse "$CI_COMMIT_SHA^") ;;
esac

git diff --check "$base" "$CI_COMMIT_SHA"
unformatted=$(git diff -z --name-only --diff-filter=ACMRT "$base" "$CI_COMMIT_SHA" -- ':(glob)backend/**/*.go' | xargs -0 -r gofmt -l)
if [ -n "$unformatted" ]; then
    printf '以下文件未通过 gofmt 检查：\n%s\n' "$unformatted" >&2
    exit 1
fi

cd backend
go vet ./...
