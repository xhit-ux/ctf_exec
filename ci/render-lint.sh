set -eu
set -o pipefail
. ci/dependency-images.sh

: "${CTF_CI_REGISTRY:?请配置 CI 镜像仓库}"
case "$CTF_CI_REGISTRY" in
    *[!A-Za-z0-9.:-]*) printf 'CI 镜像仓库地址无效。\n' >&2; exit 1 ;;
esac

printf 'variables:\n'
printf '  CTF_GO_IMAGE: "%s/ctf-exec/ci-go:%s"\n' "$CTF_CI_REGISTRY" "$(go_tool_tag)"
printf '  CTF_NODE_IMAGE: "%s/ctf-exec/ci-node:%s"\n' "$CTF_CI_REGISTRY" "$(node_tool_tag)"
printf '  CTF_TEST_MYSQL_IMAGE: "%s/ctf-exec/mysql:8.0"\n' "$CTF_CI_REGISTRY"
printf '  CTF_TEST_REDIS_IMAGE: "%s/ctf-exec/redis:7-alpine"\n' "$CTF_CI_REGISTRY"
printf '  CTF_TEST_RABBITMQ_IMAGE: "%s/ctf-exec/rabbitmq:4.2-alpine"\n' "$CTF_CI_REGISTRY"
cat ci/lint.yml
