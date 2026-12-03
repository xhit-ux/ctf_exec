import argparse
import re
import sys
from pathlib import Path

import yaml


parser = argparse.ArgumentParser(description='生成首次部署的前后端清单')
parser.add_argument('--backend-image', required=True)
parser.add_argument('--frontend-image', required=True)
args = parser.parse_args()
images = {'backend': args.backend_image, 'frontend': args.frontend_image}
for component, image in images.items():
    pattern = rf'192\.168\.132\.124:5443/ctf-exec/{component}@sha256:[0-9a-f]{{64}}'
    if re.fullmatch(pattern, image) is None:
        parser.error(f'{component} 需要使用 124 私有仓库的镜像摘要')

path = Path(__file__).with_name('app.yaml')
resources = list(yaml.safe_load_all(path.read_text(encoding='utf-8')))
for resource in resources:
    if resource['kind'] == 'Deployment':
        container = resource['spec']['template']['spec']['containers'][0]
        container['image'] = images[container['name']]

yaml.safe_dump_all(resources, sys.stdout, sort_keys=False)
