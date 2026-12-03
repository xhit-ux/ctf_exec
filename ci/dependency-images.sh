dependency_key() {
    for file do
        tr -d '\r' < "$file" | sha256sum | cut -d ' ' -f 1
    done | sha256sum | cut -d ' ' -f 1
}

go_tool_tag() {
    dependency_key backend/go.mod backend/go.sum ci/go-tools.Dockerfile
}

node_tool_tag() {
    dependency_key frontend/package.json frontend/package-lock.json ci/lint/package.json \
        ci/lint/package-lock.json ci/node-tools.Dockerfile
}

tool_tag() {
    case "$1" in
        ci-go) go_tool_tag ;;
        ci-node) node_tool_tag ;;
        *) printf '未知工具镜像：%s\n' "$1" >&2; return 1 ;;
    esac
}
