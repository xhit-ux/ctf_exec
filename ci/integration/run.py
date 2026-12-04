import os
import secrets
import subprocess
import sys
from pathlib import Path


root = Path(__file__).resolve().parents[2]
stack = 'ctf-exec-regression-' + secrets.token_hex(6)
compose = ['docker', 'compose', '--project-name', stack,
           '--file', str(Path(__file__).with_name('compose.yml'))]
env = os.environ.copy()
env['CTF_TEST_DB_PASSWORD'] = secrets.token_hex(24)
env['CTF_TEST_MQ_PASSWORD'] = secrets.token_hex(24)
workspace_tmp = root / '.cache' / 'integration' / stack
workspace_tmp.mkdir(parents=True)
for key in ('GOTMPDIR', 'TMPDIR', 'TMP', 'TEMP'):
    env[key] = str(workspace_tmp)


def address(service, port):
    output = subprocess.check_output([*compose, 'port', service, str(port)], env=env, cwd=root, text=True).strip()
    host, published_port = output.split(':')
    if host != '127.0.0.1' or not 1 <= int(published_port) <= 65535:
        raise ValueError(f'{service} 未绑定本机回环地址')
    return output


try:
    subprocess.run([*compose, 'up', '--detach', '--wait', '--wait-timeout', '150'], env=env, cwd=root, check=True)
    mysql = address('mysql', 3306)
    env['CTF_TEST_MYSQL'] = f"root:{env['CTF_TEST_DB_PASSWORD']}@tcp({mysql})/ctf_exec?parseTime=true"
    env['CTF_TEAM_TEST_MYSQL'] = env['CTF_TEST_MYSQL']
    env['CTF_TEST_REDIS'] = address('redis', 6379)
    env['CTF_TEST_RABBITMQ'] = address('rabbitmq', 5672)
    arguments = sys.argv[1:] or ['./...']
    subprocess.run(['go', 'test', '-tags=integration', '-count=1', *arguments],
                   env=env, cwd=root / 'backend', check=True)
finally:
    subprocess.run([*compose, 'down', '--volumes'], env=env, cwd=root, check=True)
    workspace_tmp.rmdir()
