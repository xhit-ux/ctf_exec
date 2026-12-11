import argparse
import json
import os
import re
import subprocess
from pathlib import Path


parser = argparse.ArgumentParser()
parser.add_argument('--kubectl', default='kubectl')
parser.add_argument('--kubeconfig', type=Path)
parser.add_argument('--namespace', default='ctf-exec')
parser.add_argument('--directory', required=True, type=Path)
parser.add_argument('--backend-container-directory', default='/app/backend', type=Path)
parser.add_argument('--storage', choices=('minio', 'filesystem'))
parser.add_argument('--minio-endpoint')
parser.add_argument('--configmap', required=True, type=Path)
parser.add_argument('--apply', action='store_true')
args = parser.parse_args()
if not args.directory.is_absolute() or not args.directory.is_dir():
    parser.error('--directory 必须是应用节点上已有的绝对目录')
if not args.backend_container_directory.is_absolute():
    parser.error('--backend-container-directory 必须是绝对目录')

backend = args.directory / 'backend'
public = args.directory / 'frontend'
nginx = args.directory / 'nginx'
for path in (backend, public, nginx):
    if not path.is_dir():
        parser.error(f'配置目录不存在：{path}')
for path in (public / 'runtime-config.js', nginx / 'default.conf'):
    if not path.is_file():
        parser.error(f'配置文件不存在：{path}')

configmap = json.loads(args.configmap.read_text(encoding='utf-8'))
if configmap['kind'] != 'ConfigMap':
    parser.error('--configmap 必须是非敏感 ConfigMap 的 JSON 副本')
configuration = configmap['data']
configuration.update({
    'DB_HOST': f'mysql.{args.namespace}.svc.cluster.local',
    'DB_PORT': '3306',
    'REDIS_HOST': f'redis.{args.namespace}.svc.cluster.local',
    'REDIS_PORT': '6379',
    'RABBITMQ_HOST': f'rabbitmq.{args.namespace}.svc.cluster.local',
    'RABBITMQ_PORT': '5672',
})
if args.storage:
    configuration['MINIO_ENABLED'] = 'true' if args.storage == 'minio' else 'false'
if args.minio_endpoint:
    configuration['MINIO_ENDPOINT'] = args.minio_endpoint
if not configuration.get('MINIO_ENDPOINT'):
    configuration['MINIO_ENDPOINT'] = f'minio.{args.namespace}.svc.cluster.local:9000'
for key, value in configuration.items():
    if not re.fullmatch(r'[A-Z0-9_]+', key) or any(char in value for char in "'\r\n"):
        parser.error(f'环境变量需要人工填写：{key}')

kubectl = [args.kubectl, '-n', args.namespace]
if args.kubeconfig:
    kubectl.extend(['--kubeconfig', str(args.kubeconfig)])


def patch(component, mounts, settings):
    container = {'name': component, **settings, 'volumeMounts': []}
    volumes = []
    for name, source, target in mounts:
        volumes.append({'name': name, 'hostPath': {'path': str(source), 'type': 'Directory'}})
        container['volumeMounts'].append({'name': name, 'mountPath': target, 'readOnly': True})
    spec = {'containers': [container], 'volumes': volumes}
    payload = json.dumps({'spec': {'template': {'spec': spec}}})
    command = [*kubectl, 'patch', 'deployment', f'ctf-exec-{component}', '--type=strategic', '--patch', payload]
    subprocess.run([*command, '--dry-run=server'], check=True)
    return command


deployment = json.loads(subprocess.check_output([*kubectl, 'get', 'deployment', 'ctf-exec-backend', '-o', 'json']))
backend_container = next(container for container in deployment['spec']['template']['spec']['containers']
                         if container['name'] == 'backend')
env_from = [source for source in backend_container.get('envFrom', [])
            if source.get('configMapRef', {}).get('name') != configmap['metadata']['name']]

backend_patch = patch('backend', [('backend-runtime', backend, str(args.backend_container_directory))], {
    'env': [{'name': 'CTF_ENV_FILE', 'value': str(args.backend_container_directory / '.env')}],
    'envFrom': env_from,
})
frontend_patch = patch('frontend', [('nginx-runtime', nginx, '/etc/nginx/conf.d'),
                                     ('frontend-runtime', public, '/etc/ctf-exec/frontend')], {})
if args.apply:
    env_file = backend / '.env'
    if not env_file.exists():
        descriptor = os.open(env_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
        with os.fdopen(descriptor, 'w', encoding='utf-8') as output:
            output.writelines(f"{key}='{value}'\n" for key, value in sorted(configuration.items()))
    for component, command in (('backend', backend_patch), ('frontend', frontend_patch)):
        subprocess.run(command, check=True)
        subprocess.run([*kubectl, 'rollout', 'status', f'deployment/ctf-exec-{component}', '--timeout=180s'], check=True)
