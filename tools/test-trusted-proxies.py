#!/usr/bin/env python3
"""Exercise persisted remote-proxy policy with real Caddy and a running server.

Caddy binds its frontends to loopback but connects to the backend through a
non-loopback interface. Thus SpawnPoint observes a real remote TCP peer, not a
rewritten RemoteAddr. All data, CA material and processes are disposable.
"""
import argparse
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import secrets
import socket
import ssl
import subprocess
import sys
import tempfile


spec = importlib.util.spec_from_file_location(
    'caddy_fixture', Path(__file__).with_name('test-caddy-https.py'))
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)
check, Client, ready = fixture.check, fixture.Client, fixture.ready


def non_loopback_address(explicit):
    candidates, failures = [explicit] if explicit else [], []
    if not explicit:
        try:
            candidates += [entry[4][0] for entry in socket.getaddrinfo(
                socket.gethostname(), None, socket.AF_INET, socket.SOCK_STREAM)]
        except OSError as error:
            failures.append(f'hostname: {error}')
        try:
            # UDP connect selects a route/source address without sending data.
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as route:
                route.connect(('192.0.2.1', 9))
                candidates.append(route.getsockname()[0])
        except OSError as error:
            failures.append(f'route: {error}')
    for candidate in dict.fromkeys(candidates):
        try:
            address = ipaddress.ip_address(candidate)
            if (address.version != 4 or address.is_loopback or address.is_unspecified or
                    address.is_multicast or str(address) == '255.255.255.255'):
                raise ValueError('requires a non-loopback unicast IPv4 address')
            # Verify this is an address on the test machine, never a remote host.
            with socket.socket() as probe:
                probe.bind((str(address), 0))
            return str(address)
        except (ValueError, OSError) as error:
            failures.append(f'{candidate}: {error}')
    raise RuntimeError('a real local non-loopback IPv4 interface is required; '
                       'use --peer-address. ' + '; '.join(failures))


def scenario(executable, caddy, root, peer, use_cli=False):
    backend, tls_port, http_port = [fixture.free_port() for _ in range(3)]
    check(len({backend, tls_port, http_port}) == 3, 'unique fixture ports')
    password, setup_token = secrets.token_urlsafe(32), secrets.token_urlsafe(32)
    env = {**os.environ, 'SPAWNPOINT_HOST': '0.0.0.0',
           'SPAWNPOINT_PORT': str(backend), 'SPAWNPOINT_DB_PATH': str(root / 'test.db'),
           'SPAWNPOINT_LOG_DIR': str(root / 'logs'), 'SPAWNPOINT_SETUP_TOKEN': setup_token,
           'SPAWNPOINT_API_TOKENS': ''}
    env.pop('SPAWNPOINT_TRUST_LOOPBACK_PROXY', None)
    ca_env = {**os.environ, 'XDG_DATA_HOME': str(root / 'caddy-data'),
              'XDG_CONFIG_HOME': str(root / 'caddy-config')}
    config = root / 'Caddyfile'
    config.write_text('''{
    admin off
    auto_https disable_redirects
    skip_install_trust
    storage file_system {
        root %s
    }
}
https://127.0.0.1:%s {
    bind 127.0.0.1
    tls internal
    reverse_proxy %s:%s
}
http://127.0.0.1:%s {
    bind 127.0.0.1
    reverse_proxy %s:%s
}
''' % (json.dumps(str(root / 'ca')), tls_port, peer, backend, http_port, peer, backend),
                      encoding='utf-8')
    processes = []
    with (root / 'server.log').open('wb') as log, (root / 'caddy.log').open('wb') as ca_log:
        def start_server():
            proc = subprocess.Popen([executable], cwd=root, env=env, stdout=log, stderr=log)
            processes.append(proc)
            ready(lambda: local.call('/healthz').get('ok'), [proc])
            return proc

        local = Client(f'http://127.0.0.1:{backend}')
        cli = None
        if use_cli:
            cli_spec = importlib.util.spec_from_file_location(
                'native_proxy_cli', Path(__file__).with_name('test-proxy-cli.py'))
            cli_module = importlib.util.module_from_spec(cli_spec)
            cli_spec.loader.exec_module(cli_module)
            cli = cli_module.ProxyCLI(executable, local.base, root)
        try:
            server = start_server()
            original_pid = server.pid
            local.call('/auth/setup', {'login': 'proxy-admin', 'name': 'Proxy administrator',
                                      'password': password, 'setup_token': setup_token})
            processes.append(subprocess.Popen(
                [caddy, 'run', '--config', str(config), '--adapter', 'caddyfile'],
                cwd=root, env=ca_env, stdout=ca_log, stderr=ca_log))
            root_ca = ready(lambda: next((root / 'ca').rglob('root.crt'), None), processes)
            https = Client(f'https://127.0.0.1:{tls_port}', ssl.create_default_context(cafile=str(root_ca)))
            plain = Client(f'http://127.0.0.1:{http_port}')
            me = ready(lambda: https.call('/auth/me'), processes)
            check(not me['runtime']['secure'] and not me['runtime']['https'],
                  'unregistered actual remote peer is not trusted')
            credentials = {'method': 'local', 'login': 'proxy-admin', 'password': password}
            https.call('/auth/login', credentials, expected=403)

            def state():
                return local.call('/api/access/state')

            def change(action, expected=200, client=local, **fields):
                revision = state()['revision']
                return client.call('/api/access/admin',
                                   {'action': action, 'revision': revision, **fields}, expected=expected)

            check(state()['db']['trustedProxies'] == [], 'no example proxies in new installation')
            if cli:
                cli.call('add', '--name', 'Storage Caddy', '--address', peer)
            else:
                change('proxy.upsert', proxy={'name': 'Storage Caddy', 'address': peer, 'enabled': True})
            saved = state()
            proxy = saved['db']['trustedProxies'][0]
            check(proxy['address'] == peer and proxy['enabled'], 'proxy persisted into shared administrator policy')
            check(server.pid == original_pid and server.poll() is None, 'registration did not restart server')
            me = https.call('/auth/me')
            check(me['runtime']['secure'] and me['runtime']['https'], 'next real Caddy request recognizes HTTPS')
            https.call('/auth/login', credentials)
            check(any(cookie.name == 'sp_session' and cookie.secure and
                      cookie.has_nonstandard_attr('HttpOnly') and
                      cookie.get_nonstandard_attr('SameSite') == 'Strict' for cookie in https.jar),
                  'remote proxy login issues Secure HttpOnly SameSite cookie')
            check(https.call('/auth/me')['user']['role'] == 'admin', 'remote session survives another request')
            https.call('/auth/setup-info', expected=403)
            https.call('/auth/proxy-cli-info?nonce=' + 'a' * 64, expected=403)
            https.call('/auth/proxy-cli', {'action': 'list'}, expected=403)
            https.call('/auth/heartbeat', {}, expected=403, headers={'Origin': plain.base})
            https.call('/auth/heartbeat', {}, expected=403, headers={'X-CSRF-Token': 'invalid'})
            https.call('/auth/heartbeat', {})
            for headers in [None, {'X-Forwarded-Proto': 'https',
                                    'X-Forwarded-Host': f'127.0.0.1:{http_port}',
                                    'X-Forwarded-For': '127.0.0.1'}]:
                check(not plain.call('/auth/me', headers=headers)['runtime']['secure'],
                      'HTTP frontend remains insecure even with client-supplied proxy headers')
                plain.call('/auth/login', credentials, expected=403, headers=headers)

            revision = state()['revision']
            for address in [peer + '/32', '0.0.0.0/0', '127.0.0.0/8', 'storage.local']:
                change('proxy.upsert', expected=400,
                       proxy={'name': 'Invalid or duplicate', 'address': address, 'enabled': True})
            check(state()['revision'] == revision, 'invalid and duplicate rules do not change saved revision')

            change('proxy.upsert', proxy={**proxy, 'enabled': False})
            check(not https.call('/auth/me')['runtime']['secure'], 'disable takes effect immediately')
            https.call('/api/access/state', expected=401)
            change('proxy.upsert', proxy=proxy)
            check(https.call('/auth/me')['user'] is not None, 're-enable restores transport for valid session')
            change('proxy.upsert', proxy={**proxy, 'address': '192.0.2.123'})
            https.call('/api/access/state', expected=401)
            change('proxy.upsert', proxy={**proxy, 'name': 'Renamed Caddy', 'address': peer + '/32'})
            check(state()['db']['trustedProxies'][0]['address'] == peer, 'host-sized CIDR is canonicalized')
            check(https.call('/auth/me')['user'] is not None, 'address edit takes effect immediately')

            # The successful deletion response uses its initial snapshot. Its next
            # request must lose trust, even with the same still-valid session cookie.
            change('proxy.delete', client=https, id=proxy['id'])
            check(state()['db']['trustedProxies'] == [], 'active proxy may be deleted through itself')
            https.call('/api/access/state', expected=401)
            check(server.pid == original_pid and server.poll() is None, 'all policy changes applied without restart')
            if cli:
                cli.call('add', '--name', 'Persistent Caddy', '--address', peer)
            else:
                change('proxy.upsert', proxy={'name': 'Persistent Caddy', 'address': peer, 'enabled': True})
            check(https.call('/auth/me')['user'] is not None, 'local administrator can recover deleted proxy')

            server.terminate()
            server.wait(timeout=15)
            # Remote policy is independent of an explicitly disabled local proxy.
            env['SPAWNPOINT_TRUST_LOOPBACK_PROXY'] = '0'
            server = start_server()
            me = ready(lambda: https.call('/auth/me'), [server, processes[1]])
            check(me['user'] is not None and me['runtime']['https'], 'policy and session survive a real server restart')
            saved = state()['db']
            check(saved['trustedProxies'][0]['name'] == 'Persistent Caddy', 'saved proxy recovered from SQLite')
            check(saved['proxyPolicy']['loopbackMode'] == 'disabled', 'built-in policy reflects loopback opt-out')
            audit = [row for row in saved['audit'] if '프록시' in row['action']]
            check(len(audit) == 7, 'successful proxy changes leave administrator audit history')
            if cli:
                check(len([row for row in audit if row['actor'] == 'local-cli']) == 2,
                      'CLI initial registration and recovery recorded separately from GUI changes')
                check(cli.state()['proxies'] == saved['trustedProxies'], 'CLI sees persisted GUI policy after restart')
            print(f'PASS: {fixture.CHECKS} checks; actual non-loopback Caddy peer {peer}, hot policy, '
                  'TLS login, cookies, Origin/CSRF, revoke/recover and SQLite reload')
        except Exception:
            log.flush()
            ca_log.flush()
            for path in [root / 'server.log', root / 'caddy.log']:
                print(f'{path.name} (last 40 lines):', file=sys.stderr)
                print('\n'.join(path.read_text(errors='replace').splitlines()[-40:]), file=sys.stderr)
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
    parser.add_argument('--caddy')
    parser.add_argument('--download-caddy', action='store_true')
    parser.add_argument('--peer-address', help='a non-loopback IPv4 address on this test machine')
    parser.add_argument('--use-cli', action='store_true', help='use real privileged CLI for initial registration and recovery')
    args = parser.parse_args()
    peer = non_loopback_address(args.peer_address)
    with tempfile.TemporaryDirectory(prefix='spawnpoint-remote-proxy-') as directory:
        root = Path(directory)
        caddy = str(Path(args.caddy).resolve()) if args.caddy else None
        if args.download_caddy:
            caddy = fixture.download_caddy(root)
        if not caddy:
            parser.error('provide --caddy or --download-caddy')
        scenario(str(Path(args.executable).resolve()), caddy, root, peer, use_cli=args.use_cli)


if __name__ == '__main__':
    main()
