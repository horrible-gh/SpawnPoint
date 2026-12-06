#!/usr/bin/env python3
"""Run the actual privileged proxy CLI against a disposable running SpawnPoint.

Linux requires root or non-interactive sudo; Windows requires an elevated shell.
The service itself runs as the invoking test user. No installed service, firewall,
OS account or real application data is modified.
"""
import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import sys
import tempfile


spec = importlib.util.spec_from_file_location(
    'proxy_cli_fixture', Path(__file__).with_name('test-caddy-https.py'))
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)
check, Client, ready = fixture.check, fixture.Client, fixture.ready


def elevated_prefix():
    if os.name == 'nt' or os.geteuid() == 0:
        return []
    sudo = shutil.which('sudo')
    if not sudo or subprocess.run([sudo, '-n', 'true'], capture_output=True).returncode:
        raise RuntimeError('real CLI integration requires root or non-interactive sudo; '
                           'the production privilege check is never bypassed')
    return [sudo, '-n']


class ProxyCLI:
    def __init__(self, executable, url, cwd):
        self.executable, self.url, self.cwd = executable, url, cwd
        self.prefix = elevated_prefix()
        self.outputs = []
        # A CLI started in an unrelated directory/environment must discover the
        # running service's database and must ignore HTTP proxy configuration.
        self.overrides = {
            'SPAWNPOINT_DB_PATH': str(cwd / 'wrong.db'), 'SPAWNPOINT_PORT': '1',
            'HTTP_PROXY': 'http://127.0.0.1:1', 'HTTPS_PROXY': 'http://127.0.0.1:1',
            'ALL_PROXY': 'http://127.0.0.1:1', 'NO_PROXY': '',
        }

    def call(self, *args, success=True):
        command = [self.executable, 'proxy', *args, '--url', self.url]
        if self.prefix:
            # sudo normally strips variables. Set only these disposable test
            # values after elevation so the check exercises the actual CLI.
            command = self.prefix + ['env'] + [f'{k}={v}' for k, v in self.overrides.items()] + command
        result = subprocess.run(command, cwd=self.cwd,
                                env={**os.environ, **self.overrides},
                                capture_output=True, encoding='utf-8', errors='replace', timeout=25)
        self.outputs.append(result.stdout + result.stderr)
        check((result.returncode == 0) == success,
              f'proxy {args[0]} exit {result.returncode}: {result.stdout}{result.stderr}')
        return result

    def state(self):
        data = json.loads(self.call('list', '--json').stdout)
        check(data.get('ok') and isinstance(data.get('proxies'), list), 'structured CLI list')
        return data


def scenario(executable, root):
    port = fixture.free_port()
    database = root / 'service' / 'custom.db'
    database.parent.mkdir()
    cli_dir = root / 'unrelated-working-directory'
    cli_dir.mkdir()
    env = {**os.environ, 'SPAWNPOINT_HOST': '127.0.0.1', 'SPAWNPOINT_PORT': str(port),
           'SPAWNPOINT_DB_PATH': str(database), 'SPAWNPOINT_LOG_DIR': str(root / 'logs'),
           'SPAWNPOINT_API_TOKENS': ''}
    for key in ['SPAWNPOINT_SETUP_TOKEN', 'SPAWNPOINT_TRUST_LOOPBACK_PROXY']:
        env.pop(key, None)
    local = Client(f'http://127.0.0.1:{port}')
    cli = ProxyCLI(executable, local.base, cli_dir)
    password = 'Proxy!' + secrets.token_hex(24)
    processes = []
    with (root / 'server.log').open('wb') as log:
        def start_server():
            proc = subprocess.Popen([executable], cwd=root, env=env, stdout=log, stderr=log)
            processes.append(proc)
            ready(lambda: local.call('/healthz').get('ok'), [proc])
            return proc

        def gui_state():
            return local.call('/api/access/state')

        try:
            server = start_server()
            original_pid = server.pid
            help_result = subprocess.run([executable, 'proxy', '--help'], cwd=cli_dir,
                                         capture_output=True, encoding='utf-8', timeout=15)
            check(help_result.returncode == 0 and 'add' in help_result.stdout,
                  'help works without elevation or application credentials')
            if os.name != 'nt' and os.geteuid() != 0:
                denied = subprocess.run([executable, 'proxy', 'list', '--url', local.base],
                                        cwd=cli_dir, capture_output=True, encoding='utf-8', timeout=15)
                check(denied.returncode != 0 and 'sudo' in denied.stderr,
                      'real unelevated CLI fails before requesting protected data')

            empty = cli.state()
            check(empty['proxies'] == [], 'CLI can list before first web administrator')
            cli.call('add', '--name', 'Storage Caddy', '--address', '192.0.2.10/32')
            initial = cli.state()
            proxy = initial['proxies'][0]
            proxy_id = proxy['id']
            check(proxy['address'] == '192.0.2.10' and proxy['enabled'],
                  'first proxy added and canonicalized before first web administrator')
            key_path = Path(str(database) + '.local-admin-key')
            key_bytes = key_path.read_bytes()
            key_digest = hashlib.sha256(key_bytes).digest()
            if os.name != 'nt':
                check(key_path.stat().st_mode & 0o777 == 0o600, 'service creates private local key')

            setup_path = Path(str(database) + '.setup-token')
            local.call('/auth/setup', {'login': 'proxy-admin', 'name': 'Proxy administrator',
                                      'password': password, 'setup_token': setup_path.read_text().strip()})
            check(not setup_path.exists() and key_path.exists(),
                  'administrator bootstrap consumes only setup token, preserving CLI key')
            check(gui_state()['db']['trustedProxies'] == initial['proxies'],
                  'GUI sees CLI-created policy in the real service database')

            revision = cli.state()['revision']
            for address in ['192.0.2.10', '0.0.0.0/0', '127.0.0.1', 'storage.local']:
                cli.call('add', '--name', 'Invalid', '--address', address, success=False)
            check(cli.state()['revision'] == revision, 'invalid and duplicate CLI additions are atomic')

            cli.call('update', '--id', proxy_id, '--name', 'Renamed by CLI')
            renamed = cli.state()['proxies'][0]
            check(renamed == {**proxy, 'name': 'Renamed by CLI'},
                  'name-only update preserves address and enabled state')
            cli.call('disable', '--address', '192.0.2.10/32')
            check(not gui_state()['db']['trustedProxies'][0]['enabled'],
                  'canonical address selector disables same GUI entry')
            cli.call('enable', '--id', proxy_id)
            cli.call('update', '--id', proxy_id, '--address', '192.0.2.11')
            moved = cli.state()['proxies'][0]
            check(moved['name'] == 'Renamed by CLI' and moved['enabled'] and
                  moved['address'] == '192.0.2.11', 'address-only update preserves other fields')
            cli.call('add', '--name', 'Standby network', '--address', '198.51.100.99/24', '--disabled')
            check(cli.state()['proxies'][1]['address'] == '198.51.100.0/24' and
                  not cli.state()['proxies'][1]['enabled'], 'disabled network addition is canonicalized')

            gui = gui_state()
            local.call('/api/access/admin', {'action': 'proxy.upsert', 'revision': gui['revision'],
                                             'proxy': {**moved, 'name': 'Renamed by GUI'}})
            check(cli.state()['proxies'][0]['name'] == 'Renamed by GUI', 'CLI sees GUI edit immediately')
            local.call('/auth/logout', {})
            cli.call('remove', '--address', '198.51.100.42/24')
            cli.call('disable', '--id', proxy_id)
            cli.call('enable', '--address', '192.0.2.11')
            final = cli.state()
            check(len(final['proxies']) == 1 and final['proxies'][0]['enabled'],
                  'CLI manages and recovers policy with no authenticated web session')
            check(server.pid == original_pid and server.poll() is None, 'all CLI edits applied without restart')

            local.call('/auth/login', {'method': 'local', 'login': 'proxy-admin', 'password': password})
            saved = gui_state()['db']
            cli_audit = [entry for entry in saved['audit'] if entry['actor'] == 'local-cli']
            check(len(cli_audit) == 9, 'exactly one persisted audit record per successful CLI mutation')
            check(cli.state()['revision'] == final['revision'], 'list does not mutate shared policy revision')
            check(not (cli_dir / 'wrong.db').exists() and not (cli_dir / 'spawnpoint.db').exists(),
                  'CLI never creates a database from its own environment or working directory')
            check(all(key_bytes.decode().strip() not in text for text in cli.outputs),
                  'CLI never prints the protected key')

            server.terminate()
            server.wait(timeout=15)
            env['SPAWNPOINT_TRUST_LOOPBACK_PROXY'] = '0'
            server = start_server()
            reloaded = cli.state()
            check(reloaded['proxies'] == final['proxies'], 'CLI policy survives an actual server restart')
            check(reloaded['loopback_mode'] == 'disabled', 'CLI reports the separate built-in loopback policy')
            check(hashlib.sha256(key_path.read_bytes()).digest() == key_digest,
                  'server reuses protected CLI key after restart')
            cli.call('remove', '--id', proxy_id)
            check(cli.state()['proxies'] == [], 'ID selector removes persisted entry after restart')
            server.terminate()
            server.wait(timeout=15)
            offline = cli.call('list', success=False)
            check(local.base in offline.stderr and '--url' in offline.stderr,
                  'offline server error identifies target and recovery option')
            print(f'PASS: {fixture.CHECKS} checks; native privileged CLI, initial provisioning, '
                  'GUI round trip, audit, hot edits and SQLite/key persistence')
        except Exception:
            log.flush()
            print('server.log (last 30 lines):', file=sys.stderr)
            print('\n'.join((root / 'server.log').read_text(errors='replace').splitlines()[-30:]), file=sys.stderr)
            raise
        finally:
            for process in reversed(processes):
                if process.poll() is None:
                    process.terminate()
                    try:
                        process.wait(timeout=15)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait(timeout=10)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('executable')
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix='spawnpoint-proxy-cli-') as directory:
        scenario(str(Path(args.executable).resolve()), Path(directory))


if __name__ == '__main__':
    main()
