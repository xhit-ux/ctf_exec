set -eu
set -o pipefail

: "${CTF_DEPLOY_KUBECONFIG:?请配置 K3s 部署凭据}" "${CTF_DEPLOY_NAMESPACE:?请配置部署命名空间}"
: "${CTF_DEPLOY_URL:?请配置应用访问地址}"
: "${BACKEND_IMAGE:?缺少后端镜像摘要}" "${FRONTEND_IMAGE:?缺少前端镜像摘要}"

kubectl_ns() {
    kubectl --kubeconfig "$CTF_DEPLOY_KUBECONFIG" --namespace "$CTF_DEPLOY_NAMESPACE" "$@"
}

backend=deployment/ctf-exec-backend
frontend=deployment/ctf-exec-frontend
previous_backend=$(kubectl_ns get "$backend" -o 'jsonpath={.spec.template.spec.containers[?(@.name=="backend")].image}')
previous_frontend=$(kubectl_ns get "$frontend" -o 'jsonpath={.spec.template.spec.containers[?(@.name=="frontend")].image}')
: "${previous_backend:?后端 Deployment 缺少 backend 容器}" "${previous_frontend:?前端 Deployment 缺少 frontend 容器}"
for image in "$previous_backend" "$previous_frontend"; do
    case "$image" in
        *@sha256:*) ;;
        *) printf '当前镜像必须按摘要部署：%s\n' "$image" >&2; exit 1 ;;
    esac
done

verify_http() {
    origin=${CTF_DEPLOY_URL%/}
    set --
    if [ -n "${CTF_DEPLOY_CA:-}" ]; then
        set -- --cacert "$CTF_DEPLOY_CA"
    fi
    page=$(curl "$@" --fail --silent --show-error --max-time 10 "$origin/") || return 1
    printf '%s\n' "$page" | grep -F 'id="root"' >/dev/null || return 1
    curl "$@" --fail --silent --show-error --max-time 10 "$origin/api/auth/registration-hints" |
        python3 -c 'import json, sys; data = json.load(sys.stdin); sys.exit(not isinstance(data.get("registration_enabled"), bool))'
}

kubectl_ns set image "$backend" "backend=$BACKEND_IMAGE" --dry-run=server >/dev/null
kubectl_ns set image "$frontend" "frontend=$FRONTEND_IMAGE" --dry-run=server >/dev/null

if kubectl_ns set image "$backend" "backend=$BACKEND_IMAGE" &&
   kubectl_ns set image "$frontend" "frontend=$FRONTEND_IMAGE" &&
   kubectl_ns rollout status "$backend" --timeout=180s &&
   kubectl_ns rollout status "$frontend" --timeout=180s &&
   verify_http; then
    exit 0
fi

printf '发布失败，恢复前后端发布前的镜像。\n' >&2
restored=true
kubectl_ns set image "$backend" "backend=$previous_backend" || restored=false
kubectl_ns set image "$frontend" "frontend=$previous_frontend" || restored=false
if [ "$restored" = true ] && kubectl_ns rollout status "$backend" --timeout=180s &&
    kubectl_ns rollout status "$frontend" --timeout=180s && verify_http; then
    printf '已恢复前后端镜像。\n' >&2
else
    printf '恢复镜像未完成，需要检查两个 Deployment。\n' >&2
fi
exit 1
