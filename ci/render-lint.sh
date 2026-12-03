set -eu
set -o pipefail
. ci/dependency-images.sh

: "${CTF_CI_REGISTRY:?请配置 CI 镜像仓库}"
case "$CTF_CI_REGISTRY" in
    *[!A-Za-z0-9.:-]*) printf 'CI 镜像仓库地址无效。\n' >&2; exit 1 ;;
esac

printf 'include:\n  - local: ci/lint.yml\nvariables:\n'
printf '  CTF_GO_IMAGE: "%s/ctf-exec/ci-go:%s"\n' "$CTF_CI_REGISTRY" "$(go_tool_tag)"
printf '  CTF_NODE_IMAGE: "%s/ctf-exec/ci-node:%s"\n' "$CTF_CI_REGISTRY" "$(node_tool_tag)"
