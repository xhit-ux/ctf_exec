import argparse
import json
import re
import subprocess
from pathlib import Path

import yaml


root = Path(__file__).resolve().parents[2]
services = ('mysql', 'redis', 'rabbitmq', 'minio')


def get_object(kubectl, kind, name):
    data = subprocess.check_output([*kubectl, 'get', kind, name, '--ignore-not-found', '-o', 'json'])
    return json.loads(data) if data.strip() else None


def ready(node):
    return any(condition['type'] == 'Ready' and condition['status'] == 'True'
               for condition in node['status'].get('conditions', []))


def node_order(node):
    labels = node['metadata'].get('labels', {})
    purpose = labels.get('ctf-exec.io/node-purpose', '')
    dedicated = any(taint['effect'] in ('NoSchedule', 'NoExecute')
                    for taint in node['spec'].get('taints', []))
    return purpose != 'infra', dedicated, node['metadata']['name']


def apply_data(kubectl, args, infra_node, storage_class):
    namespaced = [*kubectl, '--namespace', args.namespace]
    active_services = services if not args.minio_endpoint else services[:-1]
    if set(args.image) != set(active_services):
        raise ValueError('为每个需要部署的中间件指定 --image 服务名=镜像摘要。')
    if get_object(kubectl, 'namespace', args.namespace) is None:
        raise ValueError(f'请先创建命名空间 {args.namespace} 并配置中间件凭据。')
    for kind, names in (('configmap', ('ctf-exec-config',)),
                        ('secret', ('ctf-exec-secrets', 'ctf-exec-mysql-root', 'ctf-exec-image-pull'))):
        for name in names:
            subprocess.run([*namespaced, 'get', kind, name, '-o', 'name'], check=True)
    storage = get_object(kubectl, 'storageclass', storage_class)
    if storage is None:
        raise ValueError(f'请先准备 StorageClass {storage_class}。')
    if storage_class == 'ctf-longhorn' and storage['provisioner'] != 'driver.longhorn.io':
        raise ValueError('ctf-longhorn 必须由 Longhorn 提供。')

    files = [f'00-schema.sql={root / "db" / "final.sql"}']
    seed_directory = root / 'db' / 'seed'
    for seed in sorted(seed_directory.glob('*.sql')):
        if not seed.name[0].isdigit() or seed.name <= '00-schema.sql':
            raise ValueError(f'种子文件必须在 00-schema.sql 后执行：{seed.name}')
        files.append(f'{seed.name}={seed}')
    if args.test_seed:
        files.append(f'99-ctf-exec-test.sql={Path(__file__).with_name("data") / "test-seed.sql"}')
    schema = subprocess.check_output([
        *namespaced, 'create', 'configmap', 'ctf-exec-mysql-schema',
        *(f'--from-file={item}' for item in files), '--dry-run=client', '-o', 'json'
    ])
    items = [json.loads(schema)]
    infra_name = infra_node['metadata']['name']
    tolerations = [{'key': taint['key'], 'value': taint.get('value', ''), 'effect': taint['effect'],
                    'operator': 'Equal'} for taint in infra_node['spec'].get('taints', [])
                   if taint['key'] == 'ctf-exec.io/dedicated' and taint['effect'] == 'NoSchedule']
    for service in active_services:
        current = get_object(namespaced, 'persistentvolumeclaim', f'data-{service}-0')
        if current and current['spec'].get('storageClassName') != storage_class:
            raise ValueError(f'{service} 使用其他 StorageClass，需要先完成该数据卷迁移。')
        source = Path(__file__).with_name('data') / f'{service}.yaml'
        service_resource, statefulset = yaml.safe_load_all(source.read_text(encoding='utf-8'))
        pod = statefulset['spec']['template']['spec']
        pod['affinity'] = {'nodeAffinity': {'requiredDuringSchedulingIgnoredDuringExecution': {
            'nodeSelectorTerms': [{'matchFields': [{'key': 'metadata.name', 'operator': 'In',
                                                   'values': [infra_name]}]}]
        }}}
        pod['tolerations'] = tolerations
        pod['containers'][0]['image'] = args.image[service]
        statefulset['spec']['volumeClaimTemplates'][0]['spec']['storageClassName'] = storage_class
        items.extend((service_resource, statefulset))

    for resource in items:
        resource['metadata']['namespace'] = args.namespace
    payload = json.dumps({'apiVersion': 'v1', 'kind': 'List', 'items': items})
    apply = [*namespaced, 'apply', '-f', '-']
    subprocess.run([*apply, '--dry-run=server'], input=payload, text=True, check=True)
    subprocess.run(apply, input=payload, text=True, check=True)
    for service in active_services:
        subprocess.run([*namespaced, 'rollout', 'status', f'statefulset/{service}', '--timeout=360s'], check=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--context')
    parser.add_argument('--infra-node')
    parser.add_argument('--storage-class')
    parser.add_argument('--namespace', default='ctf-exec')
    parser.add_argument('--minio-endpoint', default='')
    parser.add_argument('--image', action='append', default=[])
    parser.add_argument('--test-seed', action='store_true')
    parser.add_argument('--apply-data', action='store_true')
    args = parser.parse_args()
    if args.apply_data and not args.context:
        parser.error('--apply-data 必须指定 --context。')
    images = [item.split('=', 1) for item in args.image]
    if any(len(item) != 2 or not re.fullmatch(r'\S+@sha256:[0-9a-f]{64}', item[1]) for item in images):
        parser.error('--image 使用服务名=仓库地址@sha256:摘要。')
    args.image = dict(images)
    if len(images) != len(args.image):
        parser.error('每项中间件只能指定一份镜像。')
    kubectl = ['kubectl']
    if args.context:
        kubectl.extend(['--context', args.context])

    nodes = json.loads(subprocess.check_output([*kubectl, 'get', 'nodes', '-o', 'json']))['items']
    eligible = sorted((node for node in nodes if not node['spec'].get('unschedulable') and ready(node)),
                      key=node_order)
    names = [node['metadata']['name'] for node in eligible]
    if not names:
        parser.error('找不到 Ready 且可调度的节点。')
    if args.infra_node and args.infra_node not in names:
        parser.error('指定的基础设施节点必须处于 Ready 状态并允许调度。')

    mode = {1: 'single', 2: 'multi'}.get(len(names), 'cluster')
    storage_class = args.storage_class or ('ctf-longhorn' if mode == 'cluster' else 'ctf-exec-local')
    infra = args.infra_node or names[0]
    infra_node = next(node for node in eligible if node['metadata']['name'] == infra)
    service_domain = f'{args.namespace}.svc.cluster.local'
    print(json.dumps({
        'mode': mode, 'readyNodes': names, 'infraNode': infra, 'storageClass': storage_class,
        'workerNodes': [name for name in names if name != infra] if mode != 'single' else [infra],
        'databaseHost': f'mysql.{service_domain}', 'redisHost': f'redis.{service_domain}',
        'rabbitMQHost': f'rabbitmq.{service_domain}',
        'minioEndpoint': args.minio_endpoint or f'minio.{service_domain}:9000'
    }, ensure_ascii=False, indent=2), flush=True)
    if args.apply_data:
        try:
            apply_data(kubectl, args, infra_node, storage_class)
        except ValueError as error:
            parser.error(str(error))


if __name__ == '__main__':
    main()
