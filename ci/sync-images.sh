set -eu
set -o pipefail
. ci/dependency-images.sh

: "${CTF_CI_REGISTRY:?请配置镜像仓库地址}" "${CTF_SYNC_HOST:?请配置同步主机的 SSH 别名}"
: "${CTF_REGISTRY_PUSH_USER:?请配置推送账号}"
case "$CTF_CI_REGISTRY/$CTF_REGISTRY_PUSH_USER" in
    *[!A-Za-z0-9.:/_-]*) printf '镜像仓库地址或账号无效。\n' >&2; exit 1 ;;
esac
IFS= read -r password
test -n "$password"

go_image="$CTF_CI_REGISTRY/ctf-exec/ci-go:$(go_tool_tag)"
node_image="$CTF_CI_REGISTRY/ctf-exec/ci-node:$(node_tool_tag)"
docker_image="$CTF_CI_REGISTRY/ctf-exec/docker-cli:28"
nginx_image="$CTF_CI_REGISTRY/ctf-exec/nginx:stable-alpine"
kaniko=ghcr.io/osscontainertools/kaniko:v1.29.2-debug

lint_release=.cache/ci-tools
lint_archive=golangci-lint-2.11.4-linux-amd64.tar.gz
mkdir -p "$lint_release"
if [ ! -f "$lint_release/$lint_archive" ]; then
    curl --fail --silent --show-error --location --retry 2 \
        "https://github.com/golangci/golangci-lint/releases/download/v2.11.4/$lint_archive" \
        --output "$lint_release/$lint_archive.download"
    mv -- "$lint_release/$lint_archive.download" "$lint_release/$lint_archive"
fi
docker build --platform linux/amd64 --build-context "lint_release=$lint_release" -f ci/go-tools.Dockerfile -t "$go_image" .
docker build --platform linux/amd64 -f ci/node-tools.Dockerfile -t "$node_image" .
for source in docker:28-cli nginx:stable-alpine "$kaniko" alpine:3.22; do
    docker pull --platform linux/amd64 "$source"
done
docker tag docker:28-cli "$docker_image"
docker tag nginx:stable-alpine "$nginx_image"

sync_host() { ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -- "$CTF_SYNC_HOST" "$@"; }
docker save "$go_image" "$node_image" "$docker_image" "$nginx_image" "$kaniko" alpine:3.22 |
    gzip -1 | sync_host docker load

auth_dir=$(sync_host 'umask 077; mktemp -d "$HOME/.local/share/ctf-exec-registry/ci-auth.XXXXXXXX"')
case "$auth_dir" in
    *[!A-Za-z0-9./_-]*) printf '远程认证目录包含无效字符。\n' >&2; exit 1 ;;
    /*/ci-auth.*) ;;
    *) printf '远程认证目录无效。\n' >&2; exit 1 ;;
esac
cleanup() { sync_host "rm -f -- '$auth_dir/config.json' && rmdir -- '$auth_dir'"; }
trap cleanup EXIT
printf '%s\n' "$password" |
    sync_host "docker --config '$auth_dir' login '$CTF_CI_REGISTRY' --username '$CTF_REGISTRY_PUSH_USER' --password-stdin"
unset password
for image in "$go_image" "$node_image" "$docker_image" "$nginx_image"; do
    sync_host "docker --config '$auth_dir' push '$image'"
done
