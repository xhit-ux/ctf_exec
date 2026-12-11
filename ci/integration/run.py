import json
import os
import secrets
import socket
import subprocess
import sys
import time
import xml.etree.ElementTree as ET
from pathlib import Path


root = Path(__file__).resolve().parents[2]
stack = 'ctf-exec-regression-' + secrets.token_hex(6)
compose = ['docker', 'compose', '--project-name', stack,
           '--file', str(Path(__file__).with_name('compose.yml'))]
env = os.environ.copy()
env['CTF_TEST_DB_PASSWORD'] = secrets.token_hex(24)
env['CTF_TEST_MQ_PASSWORD'] = secrets.token_hex(24)
report_dir = root / ('ci-reports' if os.environ.get('CI') == 'true' else f'.cache/integration/{stack}')
report_dir.mkdir(parents=True, exist_ok=True)
workspace_tmp = report_dir / 'work'
workspace_tmp.mkdir()
for key in ('GOTMPDIR', 'TMPDIR', 'TMP', 'TEMP'):
    env[key] = str(workspace_tmp)
gitlab = sys.argv[1:2] == ['--gitlab']
unit = sys.argv[1:2] == ['--unit']
arguments = sys.argv[2:] if gitlab or unit else sys.argv[1:]
suite_name = 'unit' if unit else 'integration'
started = time.monotonic()
suite = ET.Element('testsuite', name=suite_name)
forwarders = []


def log(level, message):
    print(f'[{level}] [{suite_name}] {message}', file=sys.stderr if level == 'ERROR' else sys.stdout, flush=True)


def address(service, port):
    output = subprocess.check_output([*compose, 'port', service, str(port)], env=env, cwd=root, text=True).strip()
    host, published_port = output.split(':')
    if host != '127.0.0.1' or not 1 <= int(published_port) <= 65535:
        raise ValueError(f'{service} 未绑定本机回环地址')
    return output


def configure_gitlab_services():
    env['CTF_TEST_DB_PASSWORD'] = os.environ['CTF_TEST_DB_PASSWORD']
    env['CTF_TEST_MQ_PASSWORD'] = os.environ['CTF_TEST_MQ_PASSWORD']
    env['MYSQL_PWD'] = env['CTF_TEST_DB_PASSWORD']
    mysql = ['mariadb', '--ssl', '--disable-ssl-verify-server-cert', '--protocol=tcp',
             '--host=mysql-ci', '--user=root', '--connect-timeout=3']
    log('INFO', '等待 mysql-ci:3306 接受连接。')
    until = time.monotonic() + 120
    while True:
        probe = subprocess.run([*mysql, '-e', 'SELECT 1'], env=env, capture_output=True, text=True)
        if probe.returncode == 0:
            break
        if time.monotonic() >= until:
            diagnostic = probe.stderr.replace(env['CTF_TEST_DB_PASSWORD'], '[REDACTED]')
            (report_dir / 'mysql-ready.log').write_text(diagnostic, encoding='utf-8')
            log('ERROR', diagnostic.strip())
            raise RuntimeError('MySQL 等待超时，检查 mysql-ready.log。')
        time.sleep(2)
    log('INFO', '导入 db/final.sql。Redis 与 RabbitMQ 通过作业网络访问。')
    with (root / 'db' / 'final.sql').open('rb') as schema:
        subprocess.run(mysql, env=env, stdin=schema, check=True)
    del env['MYSQL_PWD']
    for service, port in (('mysql-ci', 3306), ('redis-ci', 6379), ('rabbitmq-ci', 5672)):
        forwarder = subprocess.Popen([
            'socat', f'TCP4-LISTEN:{port},bind=127.0.0.1,reuseaddr,fork', f'TCP:{service}:{port}'
        ], env=env)
        forwarders.append(forwarder)
        deadline = time.monotonic() + 5
        while True:
            if forwarder.poll() is not None:
                raise RuntimeError(f'{service} 的回环转发启动失败。')
            try:
                with socket.create_connection(('127.0.0.1', port), timeout=1):
                    break
            except OSError:
                if time.monotonic() >= deadline:
                    raise RuntimeError(f'等待 {service} 的回环转发超时。')
                time.sleep(0.1)
    log('INFO', '测试通过作业容器的回环端口连接专属网络内的三个服务。')
    return '127.0.0.1:3306', '127.0.0.1:6379', '127.0.0.1:5672'


def case(package, name, elapsed):
    return ET.SubElement(suite, 'testcase', classname=package, name=name, time=str(elapsed))


def run_tests():
    flags = [] if unit else ['-tags=integration']
    selection = arguments or ['./...']
    command = ['go', 'test', '-json', '-count=1', f'-coverprofile={report_dir / (suite_name + ".cover")}',
               *flags, *selection]
    log('INFO', '开始编译 Go 测试依赖，编译完成后逐包输出状态。')
    cases = {}
    with (report_dir / f'{suite_name}.jsonl').open('w', encoding='utf-8') as trace:
        with subprocess.Popen(command, env=env, cwd=root / 'backend', stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, text=True, encoding='utf-8', errors='replace') as process:
            for line in process.stdout:
                for key in ('CTF_TEST_DB_PASSWORD', 'CTF_TEST_MQ_PASSWORD'):
                    line = line.replace(env[key], '[REDACTED]')
                trace.write(line)
                try:
                    event = json.loads(line)
                except json.JSONDecodeError:
                    print(line, end='', flush=True)
                    continue
                package = event.get('Package') or event.get('ImportPath', 'go test')
                name = event.get('Test')
                action = event.get('Action')
                elapsed = event.get('Elapsed', 0)
                if action in ('start', 'run'):
                    log('INFO', f'{package} {name or "开始检查"}')
                if action in ('output', 'build-output'):
                    print(event['Output'], end='', flush=True)
                if name and action in ('pass', 'fail', 'skip'):
                    row = case(package, name, elapsed)
                    cases.setdefault(package, []).append(row)
                    if action == 'skip':
                        ET.SubElement(row, 'skipped')
                    if action == 'fail':
                        ET.SubElement(row, 'failure', message='用例失败，见 Go 测试日志。')
                if not name and action in ('pass', 'fail', 'skip', 'build-fail'):
                    log('ERROR' if action in ('fail', 'build-fail') else 'INFO', f'{package} {action} {elapsed:.2f} 秒')
                    if action in ('fail', 'build-fail') and not any(row.find('failure') is not None for row in cases.get(package, [])):
                        ET.SubElement(case(package, '包执行', elapsed), 'failure', message='包执行失败，见 Go 测试日志。')
            return process.wait()


status = 0
try:
    if not unit:
        if gitlab:
            mysql, redis, rabbitmq = configure_gitlab_services()
        else:
            log('INFO', '启动独立的 MySQL、Redis 和 RabbitMQ。')
            subprocess.run([*compose, 'up', '--detach', '--wait', '--wait-timeout', '150'], env=env, cwd=root, check=True)
            mysql, redis, rabbitmq = address('mysql', 3306), address('redis', 6379), address('rabbitmq', 5672)
        env['CTF_TEST_MYSQL'] = f"root:{env['CTF_TEST_DB_PASSWORD']}@tcp({mysql})/ctf_exec?parseTime=true"
        env['CTF_TEAM_TEST_MYSQL'] = env['CTF_TEST_MYSQL']
        env['CTF_TEST_REDIS'] = redis
        env['CTF_TEST_RABBITMQ'] = rabbitmq
    status = run_tests()
    if status == 0:
        coverage = subprocess.check_output(
            ['go', 'tool', 'cover', '-func', str(report_dir / (suite_name + '.cover'))],
            cwd=root / 'backend', env=env, encoding='utf-8'
        )
        (report_dir / f'{suite_name}-coverage.txt').write_text(coverage, encoding='utf-8')
        total = coverage.strip().splitlines()[-1].split()[-1]
        log('INFO', f'语句覆盖率 ({suite_name}): {total}')
except (OSError, RuntimeError, ValueError, subprocess.CalledProcessError) as error:
    status = 1
    log('ERROR', str(error))
    ET.SubElement(case(suite_name, '测试环境准备', time.monotonic() - started), 'error', message=str(error))
finally:
    for forwarder in forwarders:
        forwarder.terminate()
        forwarder.wait()
    if not gitlab and not unit:
        try:
            if status:
                log('WARN', '采集服务状态和日志。')
                with (report_dir / 'compose.log').open('w', encoding='utf-8') as diagnostics:
                    for args in (['ps', '--all'], ['logs', '--no-color', '--tail', '100']):
                        result = subprocess.run([*compose, *args], env=env, cwd=root, capture_output=True, text=True, encoding='utf-8', errors='replace')
                        output = result.stdout + result.stderr
                        for key in ('CTF_TEST_DB_PASSWORD', 'CTF_TEST_MQ_PASSWORD'):
                            output = output.replace(env[key], '[REDACTED]')
                        diagnostics.write(output)
        except OSError as error:
            log('WARN', f'无法采集服务诊断：{error}')
        finally:
            try:
                cleanup = subprocess.run([*compose, 'down', '--volumes'], env=env, cwd=root, check=False)
                if cleanup.returncode:
                    log('ERROR', f'清理测试环境失败，退出码 {cleanup.returncode}。')
                    ET.SubElement(case(suite_name, '测试环境清理', 0), 'error', message='清理命令失败。')
                    status = status or cleanup.returncode
            except OSError as error:
                log('ERROR', str(error))
                ET.SubElement(case(suite_name, '测试环境清理', 0), 'error', message=str(error))
                status = status or 1
    elapsed = time.monotonic() - started
    suite.set('tests', str(len(suite)))
    suite.set('failures', str(len(suite.findall('./testcase/failure'))))
    suite.set('errors', str(len(suite.findall('./testcase/error'))))
    suite.set('skipped', str(len(suite.findall('./testcase/skipped'))))
    suite.set('time', f'{elapsed:.2f}')
    ET.ElementTree(suite).write(report_dir / f'{suite_name}.xml', encoding='utf-8', xml_declaration=True)
    workspace_tmp.rmdir()
    log('ERROR' if status else 'OK', f'退出码 {status}，耗时 {elapsed:.2f} 秒，JUnit 报告 {suite_name}.xml。')
sys.exit(status)
