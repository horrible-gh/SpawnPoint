# SpawnPoint

SpawnPoint is a lightweight service for creating uniquely identified task instances and managing local subprocesses from a browser. The API, Runner UI, and process manager ship as **one Go executable** serving one port; the dashboard, SQL queries and migration scripts are compiled into it, so `spawnpoint.exe` is the only runtime artifact. Nothing else has to be installed on the target machine.

![SpawnPoint dashboard](assets/images/SpawnPoint.png)

## 사용자·권한 관리 (feature/access-control)

OS 계정 / SpawnPoint 계정 로그인, 관리자·사용자·그룹·프로세스 권한 관리가 추가되었습니다.
첫 실행 시 로그인 화면의 OS 관리자 인증 또는 서버 로컬의 `sudo ./spawnpoint admin init`
(Windows는 관리자 권한 PowerShell의 `.\spawnpoint.exe admin init`)으로 관리자를 생성하세요.
기존 프로세스/자동 시작은 유지됩니다.
**기존 무범위 API 토큰은 인증 우회에 사용할 수 없습니다. 연동은 새 사용자·그룹 범위 토큰으로 전환해야 합니다.**
설정, 권한 모델, 제한 사항 및 업그레이드는 [접근 관리 문서](docs/access-control.md)를 참고하세요.

다른 서버의 Caddy를 사용하는 경우 SpawnPoint 서버에서
`sudo /opt/spawnpoint/spawnpoint proxy add --name "Storage" --address <Caddy-서버-IP>`로
프록시를 등록합니다. GUI 로그인 없이 최초 등록·복구할 수 있으며 **관리자 → 인증·보안 →
신뢰 프록시**에서도 같은 목록을 관리합니다. 설정은 SQLite에 저장되고 재시작 없이 적용됩니다.
최초 등록과 복구는 [신뢰 프록시 설정](docs/trusted-proxies.md)을 참고하세요.

## Features

- Validates spawn requests and allocates collision-resistant instance IDs.
- Deduplicates repeated requests within a configurable time window.
- Persists spawn records and Runner commands in SQLite.
- Starts, stops, restarts, updates, and deletes OS subprocess registrations.
- Streams combined process output through a polling log API.
- Serves the Runner UI and JSON API from the same HTTP server.
- Supports optional Bearer-token authentication.
- Runs in console mode or under the Windows service control manager, from the same executable.

## Quick start

SpawnPoint requires Go 1.26 or later to build. It has no runtime dependency beyond the produced executable.

On Windows, build the x64 executable with one command from the repository root:

```powershell
powershell -ExecutionPolicy Bypass -File .\tools\dist.ps1
.\dist\win64\spawnpoint.exe
```

The build script also accepts `-OutDir` to change the output directory. It does not require Git tags and restores any `GOOS`, `GOARCH`, and `CGO_ENABLED` environment variables after the build.

For a direct/manual build instead:

```powershell
$env:CGO_ENABLED = '0'
go build -trimpath -buildvcs=false -o dist/spawnpoint.exe ./cmd/spawnpoint
.\dist\spawnpoint.exe
```


### Linux x64 build

On Linux, build and run with:

```sh
sh ./tools/dist.sh
./dist/linux64/spawnpoint
```

The shell script builds a static Linux amd64 executable at `dist/linux64/spawnpoint`.
It uses an installed compatible Go toolchain when available. On Linux amd64/arm64
hosts without Go 1.26 or newer, it automatically downloads the pinned official Go
1.26.11 archive, verifies its SHA-256 checksum, and extracts it into the ignored
`.tmp/toolchains/` directory. No sudo or global PATH change is required.
Subsequent builds reuse that toolchain. Downloads require trusted HTTPS access
to go.dev/dl.google.com (and Go module servers), curl or wget, tar and sha256sum.
The script still targets Linux amd64, even when cross-building on arm64.
Windows source builds and non-Linux hosts still require a compatible installed Go.
No Git tags or C toolchain are required.

The server starts on `http://127.0.0.1:7527` by default:

- Runner UI: `GET /`
- Health check: `GET /healthz`
- Spawn API: `POST /spawn`
- Process API: `/processes*`
- API specification: `/help`

Open the UI, enter a command line (optionally a name, working directory and environment variables) and register it — it starts immediately, and Run / Stop / Restart and the log view manage it from there. `Ctrl+C` stops the server.

The program has no command-line options; everything is configured through environment variables. Set them before starting:

```powershell
$env:SPAWNPOINT_HOST = '127.0.0.1'
$env:SPAWNPOINT_PORT = '7527'
$env:SPAWNPOINT_DB_PATH = 'C:\ProgramData\SpawnPoint\spawnpoint.db'
$env:SPAWNPOINT_LOG_DIR = 'C:\ProgramData\SpawnPoint\logs'
.\dist\spawnpoint.exe
```

Authentication is disabled when `SPAWNPOINT_API_TOKENS` is unset. For a token-protected deployment:

```powershell
$env:SPAWNPOINT_API_TOKENS = 'tok-a,tok-b'
$env:SPAWNPOINT_DB_PATH = 'C:\ProgramData\SpawnPoint\spawnpoint.db'
.\dist\spawnpoint.exe
```

### Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `SPAWNPOINT_HOST` | `127.0.0.1` | HTTP bind address |
| `SPAWNPOINT_PORT` | `7527` | HTTP port |
| `SPAWNPOINT_DB_PATH` | `spawnpoint.db` | SQLite database path |
| `SPAWNPOINT_LOG_DIR` | `logs` | Runner process log directory |
| `SPAWNPOINT_API_TOKENS` | unset | Comma-separated allowed Bearer tokens; auth is disabled when unset |
| `SPAWNPOINT_KILL_CHILDREN_ON_EXIT` | `1` | Set to `0` to leave Runner processes alive when the server exits |

Relative database and log paths resolve against the working directory, which is why a service registration must use absolute ones.

Starting another server on an occupied port fails immediately with exit code 1 and an explanatory message. Exit codes are 0 for a normal stop, 1 for a retryable start/runtime failure, and 2 for an unrecoverable configuration or embedded asset defect.

Startup resolves configuration, opens the operations log, migrates the existing SQLite database, restores registered commands as stopped, binds the port and serves the complete API.

## Spawn API

`POST /spawn` accepts JSON. When authentication is enabled, include `Authorization: Bearer <token>`.

```json
{
  "requester": "user-a1b2c3",
  "kind": "session",
  "request_key": "req-7f3a90",
  "options": {
    "label": "nightly-build",
    "ttl_seconds": 3600
  }
}
```

A successful response contains the allocated instance:

```json
{
  "ok": true,
  "instance": {
    "id": "spwn_20260725_0001a7c3f0",
    "status": "created",
    "kind": "session",
    "requester": "user-a1b2c3",
    "created_at": "2026-07-25T13:40:12+09:00"
  }
}
```

Instance IDs use `spwn_{YYYYMMDD}_{seq}{rand}`: a daily atomic sequence, zero-padded to four digits, followed by a six-digit hexadecimal suffix. The sequence and database primary key provide the uniqueness guarantees; collisions are retried.

Repeated `request_key` values received within the 300-second deduplication window return the existing instance with `"deduplicated": true`.

### Error responses

| Condition | HTTP status | Error code |
| --- | ---: | --- |
| Invalid request | 400 | `invalid_request` |
| Missing or invalid token | 401 | `unauthorized` |
| Request body over 64 KiB | 413 | `payload_too_large` |
| Storage failure | 500 | `storage_error` |
| Unknown route | 404 | `not_found` |
| Unsupported method | 405 | `method_not_allowed` |

Errors use this shape:

```json
{
  "ok": false,
  "error": {
    "code": "invalid_request",
    "field": "requester",
    "message": "..."
  }
}
```

## Process Runner

The dashboard uses the `/processes*` routes to manage real OS subprocesses. These routes follow the same authentication policy as `/spawn`.

| Method | Route | Purpose |
| --- | --- | --- |
| `GET` | `/processes` | List registered processes and their current state |
| `POST` | `/processes` | Register and start a process |
| `GET` | `/processes/<id>` | Read one registration and its current state |
| `PUT` | `/processes/<id>` | Replace the entire registration without changing the current process state; omitted fields reset to defaults, and new values apply on the next run or restart. |
| `DELETE` | `/processes/<id>` | Delete a registration |
| `POST` | `/processes/<id>/run` | Run a stopped registration |
| `POST` | `/processes/<id>/stop` | Stop the process tree |
| `POST` | `/processes/<id>/restart` | Restart the process with the same ID |
| `GET` | `/processes/<id>/logs?offset=<bytes>` | Read log output from a byte offset |
| `GET` | `/help` | Machine-readable specification of every route, schema, error and retry rule |

Start a process with a JSON body such as:

```json
{
  "cmd": "worker.exe --mode fast",
  "label": "worker",
  "cwd": "C:\\srv\\app",
  "env": {
    "MODE": "development"
  }
}
```

Only `cmd` is required. When `label` is omitted, SpawnPoint uses the first token of the command. Commands run through the OS shell, and combined stdout and stderr are appended to `<SPAWNPOINT_LOG_DIR>/<process name>.log` (for example, `FlowGate-Dev.log`; duplicate names receive ` (2)`, ` (3)`, etc.). Existing ID-named logs and their numbered archives are automatically migrated to the readable filenames when safe; internal process IDs remain unchanged. The UI polls logs periodically. Every Run/Restart starts a fresh **visible console**: older output and restart markers stay in the log file and normal archives but are excluded from the API/UI window of the new run. The log response includes a `generation` identifier so other open browsers also clear stale output when the run changes. `Stop` by itself does not clear the console.

PUT replaces the full registration. It does not start, stop, or restart the current process. Omitted fields reset to their defaults, and the new command, working directory, and environment take effect on the next run or restart.

A successful DELETE reports both the current effect and its durability. HTTP 200 means the process was stopped and the in-memory registration and logs were removed; `persisted` says whether that deletion survives a restart, and an item deleted with `persisted:false` can be restored as `stopped` after a restart.

Process-tree termination is platform-aware: POSIX uses process-group signals, while Windows uses job objects, so stopping a registration takes down its descendants rather than orphaning them.

### Persistence and restart behavior

Runner registrations (`id`, `label`, `cmd`, `cwd`, and `env`) are stored in the same SQLite database as spawn data and reloaded on startup. Log files remain readable because they are keyed by registration ID.

Live process state is intentionally not restored. A saved PID may have been reused by the operating system, so reloaded entries start as `stopped` with `pid: null`. Use `POST /processes/<id>/run` or the dashboard Run button to start them again.

By default, SpawnPoint terminates Runner children when the server exits. Setting `SPAWNPOINT_KILL_CHILDREN_ON_EXIT=0` leaves them running, but a restarted server cannot control those old processes because it restores registrations rather than unsafe PID ownership assumptions.

## Architecture

The spawn request pipeline is:

```text
Intake → Validator → Allocator → Registrar → Responder
```

```text
cmd/spawnpoint/               server executable
internal/config/              environment-variable settings
internal/opslog/              operations log
internal/lifecycle/           startup and shutdown sequences
internal/host/                service / console mode
internal/jobs/                process containment groups
internal/runner/              shell command line, child processes, cleanup, child logs
internal/textdec/             child log decoding (UTF-8 / system code page / CP949)
internal/timefmt/             response and storage timestamps
internal/sqlsplit/            migration statement splitting
internal/dialect/             dialect selector, query loader, error interpreter
internal/dialect/sql/         embedded queries and migration scripts
internal/store/               database access and migration runner
internal/httpapi/             request front end — routes, authentication, responses
internal/apispec/             embedded machine-readable API contract and startup validation
internal/webui/               the dashboard, embedded in the executable
internal/notices/             third-party notices, embedded in the executable
tools/exitprobe/              exit-path measurement harness (not shipped)
tools/notices/               third-party notices generator (not shipped)
```

The Runner and spawn registration domains share a server and database but remain separate in their service logic.

### Windows service registration

For a one-command registration, build first, then open **an elevated PowerShell** window and run:

```powershell
powershell -ExecutionPolicy Bypass -File .\tools\dist.ps1
powershell -ExecutionPolicy Bypass -File .\tools\install-service.ps1
```

This copies the executable to `C:\Program Files\SpawnPoint\spawnpoint.exe` and registers an automatic-start service without starting it immediately. Use `-Start` to start now, or run `sc.exe start SpawnPoint` later. It runs as **LocalService**, not LocalSystem; child commands will run under that restricted account and need permissions to access their project folders. Database and logs live in `C:\ProgramData\SpawnPoint`. The listener defaults to loopback `127.0.0.1:7527`. If the service is already registered, the installer stops without modifying it.

For manual registration or a different service identity:

Registration uses Windows' standard service tools; the executable intentionally
has no install/uninstall subcommands. It detects whether the service control
manager started it; otherwise it runs in console mode. Run the following in an
elevated PowerShell session after copying the executable to its final absolute
path. Use absolute database and log paths because Windows services do not inherit
the operator's working directory or user environment.

```powershell
$exe = 'C:\Program Files\SpawnPoint\spawnpoint.exe'
sc.exe create SpawnPoint binPath= "`"$exe`"" start= auto DisplayName= "SpawnPoint"

$serviceKey = 'HKLM:\SYSTEM\CurrentControlSet\Services\SpawnPoint'
$serviceEnvironment = @(
  'SPAWNPOINT_HOST=0.0.0.0'
  'SPAWNPOINT_PORT=7527'
  'SPAWNPOINT_DB_PATH=C:\ProgramData\SpawnPoint\spawnpoint.db'
  'SPAWNPOINT_LOG_DIR=C:\ProgramData\SpawnPoint\logs'
  'SPAWNPOINT_API_TOKENS='
  'SPAWNPOINT_KILL_CHILDREN_ON_EXIT=1'
)
New-ItemProperty -Path $serviceKey -Name Environment -PropertyType MultiString `
  -Value $serviceEnvironment -Force

sc.exe failure SpawnPoint reset= 86400 `
  actions= restart/5000/restart/10000/restart/30000
sc.exe failureflag SpawnPoint 1
sc.exe start SpawnPoint
```

The final recovery action repeats after the third failure. SpawnPoint reports
exit 2 to the service manager as a clean stop, so an unrecoverable defect does
not enter that retry loop; exit 1 and other abnormal exits trigger the configured
5 s, 10 s, then 30 s recovery sequence. The process exit and operations log
still retain the original code.

To unregister, stop first and then delete only the service registration. The
database and logs are deliberately retained:

```powershell
sc.exe stop SpawnPoint
sc.exe delete SpawnPoint
```

### Linux systemd service registration

Register the Linux service under a **non-root** account with one command from the repository root (the build script installs a compatible Go toolchain locally if needed):

```sh
sudo sh ./tools/install-service.sh --start
```

The installer builds the current checkout automatically. To **update an existing service** after updating the repository source, run the same command without `--start`:

```sh
sudo sh ./tools/install-service.sh
```

For existing installations, this automatically rebuilds and atomically replaces the executable, then restarts the service **only if it was running**. An unchanged executable does not trigger a restart. If the new executable fails to start, the previous binary is restored and restarted. The existing service registration, account, environment settings, database, users and log files are preserved. Use `--source /path/to/spawnpoint` to deploy an already-built executable instead of rebuilding. Custom service registrations with a different `ExecStart` are not overwritten.

The installer places the executable in `/opt/spawnpoint/spawnpoint`, registration in `/etc/systemd/system/spawnpoint.service`, SQLite in `/var/lib/spawnpoint`, and logs in `/var/log/spawnpoint`. It enables the service on boot, but **does not start it immediately** unless `--start` is passed. If invoked with `sudo`, the current non-root user is selected automatically; use `--user` to choose a dedicated account. The service uses loopback `127.0.0.1:7527` by default and can only access files permitted to its service user.

Updates reuse the existing unit without overwriting it. To inspect the service use `systemctl status spawnpoint` and `journalctl -u spawnpoint`. To remove only the service registration (without deleting data or logs):

```sh
sudo systemctl disable --now spawnpoint
sudo rm /etc/systemd/system/spawnpoint.service
sudo systemctl daemon-reload
```

### Shell command-line assembly

Registered commands reach the OS shell with nested, unescaped double quotes;
Go's `os/exec` would re-quote them and every registered command would fail to
launch. `internal/runner` therefore hands `syscall.SysProcAttr.CmdLine` a
finished string instead of an argument vector.

The contract is pinned against `internal/runner/testdata/python_reference.json`,
a capture of the command lines the previously deployed implementation handed to
CreateProcess. It is a fixed contract value: the implementation it was measured
from is gone, and the bytes it recorded are what a registered command still has
to assemble to.

The operations log is `<SPAWNPOINT_LOG_DIR>/spawnpoint.log`, rotated at 16 MiB
with ten archived generations kept (about 176 MiB including the current file). `stopping` is written before cleanup starts, so the
reason survives even when the operating system cuts shutdown short.

### Database

SpawnPoint opens SQLite databases created by the previously deployed
implementation and shares their migration history, so an existing production
file can be upgraded in place without its schema being re-applied. Three rules
make that hold, and each is covered by a test:

- the history lives in the existing `migrations` table and stores bare
  filenames, never paths, so already-applied scripts are recognised;
- `applied_at` is left to the column default rather than written, so new rows
  match the notation of old ones;
- a script's statements and its history row share one transaction, closing the
  window where the schema had changed but nothing recorded it.

The queries and migration scripts live in `internal/dialect/sql/` and are
embedded from there (`internal/dialect/sqlassets.go`). Their directory layout
and filenames are the deployed ones, unchanged, because the migration history
records those filenames.

`internal/dialect` bundles what has to change together when the engine does: the
driver, the query loader and the error interpreter. The interpreter reads the
engine's numeric result code rather than searching the driver's message for
words like `unique`, which stops matching on any other engine and would silently
disable the duplicate-request path with it.

The schema the migration runner produces is compared against
`internal/store/testdata/python_schema.json`, captured from the previously
deployed implementation. It is a fixed contract value: it covers the exact text
of every constraint, the partial index predicate and the column defaults, and a
change to it means a deployed database would no longer match.

### Child processes and cleanup

A registered command is a shell line, so a child is never one process. Two
containment layers keep track of the tree (`internal/jobs`):

- a **server group** holding every child, with the property that the kernel
  kills its members when the last handle to it closes. It is released as the
  very last step of shutdown, so it covers the exit paths on which the server
  runs no code at all — killed from the task manager, killed for overrunning a
  shutdown budget, killed by a bug.
- a **child group** per child, so one stop request tears down that child and its
  descendants together instead of killing a shell and orphaning what it started.

A child is assigned to the server group **first** and to its own group second.
Windows makes the second job assigned the child of the first, so this is the
order that puts the server group on the outside; assigning the child group first
contains the first child and then has every later assignment refused. That is
measured, and pinned by `TestLiveAssignmentOrder`.

Child output is read through a pipe the server owns rather than by handing the
child the log file, which is what makes the file the server's to manage. The
collector is torn down only after the child is confirmed gone, so whatever the
child wrote on its way down is kept.

### Child logs: rotation, reading, notations

Runner log filenames use the process display name, not its internal `proc_...` ID.
The database retains a private stable log-filename binding, so an ordinary
label edit safely renames the current file and all `.1`–`.10` archives.
A process that is still running keeps its existing filename until its output
collector finishes (Windows does not permit renaming an open file); the rename
is retried on stop, restart, server startup or the maintenance pass. Collisions
use ` (2)`, ` (3)` and so on. File-unsafe characters are replaced with `_`,
and orphan/unowned files are never overwritten. Pre-upgrade `proc_...` logs
are migrated on startup; a locked file is left in place for a later retry.
The SQLite `log_name` migration is additive and preserves existing data.


A child log rotates at 32 MiB and keeps ten archives (`<process name>.log.1` to `.10`),
which bounds one entry at about 352 MiB. Rotation happens before the chunk that would
cross the threshold, so a chunk is never split across two files, and the new file
opens with a header line naming the time and how much was archived. A rename that
cannot happen — on Windows, a log query holding the file open — costs nothing:
the collector reopens the same file and tries again on the next chunk.

In addition to size rotation, both kinds of log rotate at a local calendar-day
boundary, with a 30-day automatic retention limit. Cleanup runs at server
startup and hourly even for idle processes. A silent process does not generate
an empty daily log; a stopped process's old current file is archived without
creating a new empty file. Either 10 generations or 30 days may shorten the
retention period. Expired log files are removed; database registrations and
process settings are never removed by log cleanup. The active writer is not
unlinked. Rotation and retention use best-effort filesystem operations; a
locked archive may be retried during later maintenance.

Reading is incremental. `GET .../logs` with no `offset` starts 256 KiB from the
end and moves forward to a line boundary; the caller sends the `next_offset` it
was given back on the next poll. One response carries at most 1 MiB. An `offset`
past the end of the file means the file was rotated underneath the caller, and
the response says `reset` so the screen redraws instead of splicing a new file
onto an old one. An `offset` that cannot be read at all falls to the recent end
rather than to zero, so one malformed parameter does not turn into a full read of
a 20 MiB file.

Windows commands write in more than one notation, so a chunk is tried as UTF-8,
then as the machine's ANSI code page, then as CP949, and each notation is judged
over the whole chunk (`internal/textdec`). A character whose tail has not been
written yet is left for the next read rather than shown broken, and the response
reports which notation was used. `internal/textdec/testdata/python_reference.json`
pins the result against the previously deployed reader — a fixed contract value,
since log files written by that reader's server are what this decoder is pointed
at. The capture records the ANSI code page it was taken on, and the comparison
skips on a machine whose code page differs.

### Request front end

`internal/httpapi` is everything between the socket and the runner. The order in
which a request is judged is part of the contract, not an implementation detail:

1. body length — over 64 KiB is refused without being read;
2. is the path defined? — an unknown one is 404 *before* authentication, so an
   unauthenticated caller is not told which paths exist;
3. is the method allowed on that path? — 405 if not;
4. authentication, for everything except `/`, `/index.html` and `/healthz`; when authentication is enabled, `/help` also requires a valid token;
5. is the body JSON, and is it an object?;
6. the field checks, reporting only the first thing that is wrong.

Responses are JSON with HTML escaping switched off. Go escapes `<`, `>` and `&`
by default, and a registered command routinely contains `>nul`; with the default
left on, a command would come back visibly different from the one that was
registered.

Two 404s exist and the message is what tells them apart: `Process not found.` is
a real operation on an identifier that is not registered, and `Unknown endpoint.`
is a path that does not exist — including `/processes/<id>/pause`, because an
operation name that is not `run`, `stop` or `restart` is not a bad method, it is
a path nobody defined.

The dashboard is compiled in (`internal/webui`) and served on `/` and
`/index.html` with `Cache-Control: no-store`, so a cached copy cannot outlive an
upgrade and talk to a server it no longer matches. It is checked at startup
alongside the SQL assets: a build that lost it stops the process instead of
serving a blank page indefinitely.

`POST /spawn` is routed, authenticated, validated and issued by the same server.
The issuer performs duplicate lookup, atomic daily-sequence allocation,
cryptographic random-tail generation, collision retry and persistence against the
same SQLite database as the runner.

## License

SpawnPoint is available under the [MIT License](LICENSE).

## Third-party notices

`spawnpoint licenses` prints the copyright and license notices of the third-party
components in the executable. It does not need a running server, a database or
administrator rights.

The notices are generated into `internal/notices/THIRD_PARTY_NOTICES.txt`. After
adding, removing or updating a dependency, regenerate the file and commit it:

```sh
go run ./tools/notices
```

CI runs `go run ./tools/notices -check` on every pull request and fails when the
file is out of date.

## Testing

```bash
go test ./...                                        # no processes are started
SPAWNPOINT_LIVE_SPAWN=1 go test ./internal/runner/ ./internal/jobs/
SPAWNPOINT_LIVE_SHUTDOWN=1 go test ./cmd/spawnpoint/  # + build, run, stop the exe
```

`go test ./...` needs nothing but a Go toolchain. The live suites are opt-in
because they start real processes.

The live shutdown tests build the executable, run it on a free port with its own
database and log directory, and stop it with a real console control event. They
never touch the running instance: stopping it takes down everything it manages.

`TestExitPath*` is the exit-path measurement: a server with two children running,
killed by an interrupt, by its console window being closed, and outright. It runs
against `tools/exitprobe`, which wires the same packages together and registers
its children from the environment; keeping it independent of the HTTP layer means
the exit-path measurement stays valid when that layer changes.

`TestLive*` in `cmd/spawnpoint` drives the request front end over a real socket
against the built executable: the dashboard, liveness, a registration that starts
a process, its log, the delete that removes both, every error response, and a
shutdown with a request still in flight.

The `testdata/python_*.json` fixtures are captures of the previously deployed
implementation — command-line bytes, database schema, and log decoding. That
implementation is no longer in the tree and the fixtures are not regenerated;
they are the compatibility contract a deployed database and a deployed log file
still hold this server to.

## Scope

SpawnPoint currently provides instance creation and Runner process management. Instance lifecycle transitions after `created`, retention policies, expired-record deletion, and alternative database engines remain outside the current scope.
