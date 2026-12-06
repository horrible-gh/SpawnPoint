# 신뢰 프록시 설정

다른 서버의 Caddy에서 HTTPS를 종료하고 SpawnPoint에 HTTP로 전달할 때 사용한다.
등록 대상은 **Caddy 서버가 SpawnPoint에 연결할 때 사용하는 IP**다.
SpawnPoint 서버 IP, 접속하는 Mac의 IP, 브라우저 도메인을 입력하는 항목이 아니다.

## 최초 등록

구버전을 사용 중이면 먼저 새 실행파일로 서비스를 업데이트하고 한 번 재시작한다.
이후 프록시 등록·변경에는 서비스 재시작이 필요 없다.

**SpawnPoint가 실행 중인 서버의 터미널**에서 등록한다. Raspberry Pi에서
SpawnPoint를 실행하고 스토리지 서버에서 Caddy를 실행한다면, 아래 명령은
Raspberry Pi에서 실행하고 주소에는 **스토리지 서버의 IP**를 넣는다.

```sh
sudo /opt/spawnpoint/spawnpoint proxy add --name "스토리지 서버" --address <Caddy-서버-IP>
sudo /opt/spawnpoint/spawnpoint proxy list
```

`<Caddy-서버-IP>`는 꺾쇠를 포함해 실제 주소로 바꾼다. 실행파일 설치 위치가
다르면 그 경로를 사용한다. Windows에서는 관리자 권한 PowerShell에서
`.\spawnpoint.exe proxy add --name "Storage" --address <Caddy-서버-IP>`를 실행한다.

저장 직후 기존 HTTPS 주소로 접속한다. 웹 로그인, 관리자 계정 최초 생성,
SSH 포트 포워딩이 프록시 등록의 선행 조건은 아니다. 서비스는 실행 중이어야 한다.
환경변수 편집이나 서비스 재시작은 필요 없다.

## CLI 명령

모든 명령은 SpawnPoint 서버 로컬에서 Linux sudo/root 또는 Windows 관리자
권한으로 실행한다. 기본 접속 주소는 `http://127.0.0.1:7527`이다. 다른 포트라면
명령 뒤에 `--url http://127.0.0.1:포트`를 붙인다. `SPAWNPOINT_PORT`도 기본 포트에
반영되지만 실행 중인 서비스의 환경변수를 자동으로 가져오지는 않는다.
서비스 리스너가 루프백 연결을 받아야 한다. `SPAWNPOINT_HOST=127.0.0.1` 또는
`0.0.0.0`이면 사용할 수 있고, LAN IP 하나에만 바인딩한 서비스에는 접속할 수 없다.
IPv6 루프백만 수신하면 `--url http://[::1]:포트`를 지정한다.

| 명령 | 예시 (`spawnpoint` 앞에 설치 경로와 필요한 `sudo`를 붙임) |
| --- | --- |
| 목록 | `spawnpoint proxy list` |
| JSON 목록 | `spawnpoint proxy list --json` |
| 추가 | `spawnpoint proxy add --name "Storage" --address 192.0.2.10` |
| 비활성 상태로 추가 | `spawnpoint proxy add --name "Standby" --address 192.0.2.11 --disabled` |
| 이름·주소 수정 | `spawnpoint proxy update --id PROXY_ID --name "Storage Caddy" --address 192.0.2.12` |
| 사용 중지 | `spawnpoint proxy disable --address 192.0.2.12` |
| 다시 사용 | `spawnpoint proxy enable --id PROXY_ID` |
| 삭제 | `spawnpoint proxy remove --address 192.0.2.12` |
| 도움말 | `spawnpoint proxy --help` |

위 IP와 `PROXY_ID`는 설명용이다. 수정 ID는 `proxy list`에서 확인한다.
`update`에서 생략한 이름·주소·사용 여부는 유지한다. `enable`, `disable`, `remove`는
`--id`와 `--address` 중 하나만 받는다. 주소로 선택할 때도 IP/CIDR 정규화를 적용한다.

CLI는 실행 중인 서버가 사용하는 DB를 조회하고 같은 설정 변경 경로로 요청한다.
실행 폴더나 CLI 쪽 `SPAWNPOINT_DB_PATH`를 보고 다른 DB를 만들지 않는다.
GUI와 같은 목록·검증·동시 변경 충돌 검사를 사용하고, 변경은 `local-cli` 행위자로
감사 기록에 남긴다. 조회는 설정이나 감사 기록을 변경하지 않는다.

서버가 없거나 CLI를 지원하지 않는 구버전이면 오류로 종료하며 먼저 서비스 시작
또는 실행파일 업데이트를 안내한다. 동시 수정 충돌은 자동 덮어쓰기하지 않는다.
목록을 확인한 뒤 다시 실행한다.

## GUI에서 관리

1. **관리자 → 인증·보안 → 신뢰 프록시**를 연다.
2. **프록시 추가**에서 이름(예: 스토리지 서버)과 Caddy 서버의 IP를 입력한다.
3. 사용 여부를 켜고 저장한다. 비밀번호 재확인 창이 나오면 현재 관리자 비밀번호를 입력한다.

CLI로 추가한 항목도 이 화면에서 수정할 수 있고, GUI 변경도 CLI 목록에 반영된다.
프록시 서버 자체의 IP가 바뀌면 GUI나 CLI에서 주소를 수정한다.

## Caddy 예시

아래의 `192.0.2.20`은 설명용 SpawnPoint 서버 주소다. 실제 주소로 교체한다.
이 주소와 별도로, SpawnPoint의 CLI 또는 관리자 화면에는 **Caddy 서버의 주소**를 등록한다.

```caddyfile
spawnpoint.pi {
    tls internal
    reverse_proxy 192.0.2.20:7527
}
```

`spawnpoint.pi`의 DNS는 Caddy 서버를 가리켜야 한다. SpawnPoint는 Caddy가
연결할 수 있는 인터페이스에서 수신해야 하며 방화벽도 해당 연결을 허용해야 한다.
브라우저의 내부 CA 인증서 신뢰는 별도로 설정한다. 신뢰 프록시 등록이 인증서를
설치하거나 Caddy와 SpawnPoint 사이의 HTTP 구간을 암호화하지는 않는다.

## 정책과 입력 형식

| 항목 | 동작 |
| --- | --- |
| 이름 | 관리용 이름 |
| IP 주소·CIDR | 단일 IPv4/IPv6 주소 또는 필요한 네트워크 범위 |
| 사용 여부 | 끄면 항목은 남기고 해당 규칙의 신뢰만 해제 |
| 로컬 프록시 | 기존 루프백 기본 정책을 표시하며 이 목록에서 편집하지 않음 |
| 저장 | 정책과 감사 기록을 같은 SQLite 트랜잭션에 저장 |
| 반영 시점 | 저장 후 시작되는 다음 요청부터 반영 |

가능하면 프록시 한 대의 IP만 등록한다. CIDR에는 그 범위의 모든 호스트를
신뢰한다는 의미가 있다. 서버는 CIDR을 네트워크 주소로 정규화하고 같은 주소의
중복 등록을 거절한다. 호스트명, URL, 포트, 전체 주소 범위(`/0`), 루프백을
포함하는 범위는 입력할 수 없다.

원격 프록시는 실제 TCP peer가 활성 규칙에 포함되고, 단일 HTTPS 스킴·일치하는
Host·유효한 전달 IP 정보가 모두 있어야 인정된다. 등록하지 않은 peer의
`X-Forwarded-*` 헤더만으로 HTTPS를 주장할 수 없다. 등록한 프록시에서도
HTTP 프런트엔드 접속은 로그인에 사용할 수 없다.

같은 서버의 Caddy에 대한 자동 인식과 기존 `SPAWNPOINT_TRUST_LOOPBACK_PROXY`
설정은 유지된다. 이 로컬 정책이 꺼져 있어도 관리자가 명시적으로 등록한 원격
프록시의 완전한 HTTPS 전달 정보는 별도로 검증한다.

## 변경과 복구

현재 접속 경로의 프록시를 비활성화·삭제하거나 주소를 변경하면 다음 요청부터
로그인과 기존 세션 사용이 거절될 수 있다. 변경 중 처리되던 요청은 시작 시점의
정책으로 완료된다. 다른 활성 CIDR 규칙에도 포함된 주소라면 그 규칙은 계속 적용된다.

접속이 막혔을 때는 SpawnPoint 서버의 터미널에서 `proxy list`로 항목을 확인하고
`proxy enable`, `proxy update` 또는 `proxy add`로 복구한다. DB 직접 수정이나
웹 로그인은 필요 없다. GUI로 변경할 때는 관리자 세션과 최근 10분 이내의
비밀번호 확인을 요구한다.

GUI만 사용해야 하는 경우에는 Mac에서
`ssh -N -L 17527:127.0.0.1:7527 sjm@<SpawnPoint-서버-IP>`로 터널을 열고
`http://localhost:17527`에서 로그인해 복구할 수도 있다.

서비스 업그레이드는 새 실행파일을 배치하기 위한 1회 재시작이 필요하다.
이후 프록시 추가·수정·삭제에는 재시작이 필요 없다. 사용자·세션·프로세스 데이터와
프록시 정책은 기존 SpawnPoint DB에 함께 저장되므로 같은 DB를 계속 사용한다.

## 로컬 CLI 인증

서버는 `<실제 DB 경로>.local-admin-key`를 자동 생성한다. Linux에서는 서비스
계정 소유의 `0600` 일반 파일, Windows에서는 서비스 계정·SYSTEM·Administrators만
접근하는 보호된 파일이다. 사용자가 키를 만들거나 환경변수에 복사할 필요는 없다.
최초 계정 생성 후 삭제되는 `.setup-token`과 별도이므로 관리자 계정 생성 뒤에도
프록시 CLI를 사용할 수 있다.

CLI 실행파일은 OS 관리자 권한을 검사하고, 서버는 보호된 키의 소유 증명과
일회용 challenge를 검증한다. 서버가 HTTP 요청만으로 호출 프로세스 UID를
검증하는 구조는 아니다. DB와 키를 소유하는 서비스 계정도 신뢰 경계에 포함된다.
키 원문은 HTTP로 전송하거나 CLI 결과에 출력하지 않는다. 인증 정보에는 명령의
전체 내용과 revision을 포함하며 challenge는 2분 뒤 만료되고 한 번만 사용할 수 있다.

전용 `/auth/proxy-cli-info`, `/auth/proxy-cli` 경로는 실제 직접 루프백 연결만 받는다.
등록된 프록시 경유 요청, 전달 헤더, 브라우저 출처·쿠키·인증 헤더는 거절한다.
CLI는 원격 URL, 환경변수 HTTP 프록시, 리다이렉트를 사용하지 않는다.
키 파일을 사용할 수 없는 경우 CLI에 오류를 안내하며 기존 GUI와 서비스는 유지한다.

## API

관리자 `GET /api/access/state` 응답의 `db.trustedProxies`에
`id`, `name`, `address`, `enabled`를 반환한다. `db.proxyPolicy.loopbackMode`는
로컬 기본 정책의 `auto`, `legacy`, `disabled` 중 하나다. 일반 사용자와 비로그인
응답에는 프록시 주소를 공개하지 않는다.

`POST /api/access/admin`에 기존 세션·CSRF 토큰과 최신 `revision`을 사용한다.

```json
{"action":"proxy.upsert","revision":12,"proxy":{"name":"스토리지 서버","address":"192.0.2.10","enabled":true}}
```

수정에는 기존 `proxy.id`를 포함한다. 삭제는 다음과 같다.

```json
{"action":"proxy.delete","revision":13,"id":"기존-프록시-ID"}
```

위 주소·revision·ID는 형식 설명용이다. 실제 상태 응답에서 받은 값을 사용한다.
동시 변경은 `409`, 재인증 필요는 `403`과 `reauth_required`로 알려 준다.

## 검증

```sh
go test ./...
go test -race ./internal/requesttransport ./internal/access ./internal/httpapi ./cmd/spawnpoint
python3 -B tools/test-proxy-cli.py ./spawnpoint
python3 -B tools/test-trusted-proxies.py ./spawnpoint --download-caddy --use-cli
```

CLI 시험은 Linux에서 비대화형 sudo가 가능하거나 root인 테스트 환경, Windows에서
관리자 권한 터미널로 실행한다. 별도 시험 서버·DB로 실제 실행파일의 최초 등록,
GUI와 CLI 간 변경 공유, 사용 중지·복구·삭제, 감사 기록 및 재시작 후 유지를 검사한다.

마지막 명령은 실제 비루프백 IPv4 인터페이스가 있는 테스트 머신에서 실행한다.
공식 Caddy 릴리스를 체크섬으로 검증해 임시 디렉터리에서 실행하며, TLS
프런트엔드는 localhost에 바인딩하고 HTTP 백엔드에는 실제 비루프백 IP로 연결한다.
등록 전 거부, CLI 등록 직후 HTTPS 로그인·Secure 쿠키, Origin/CSRF, HTTP 헤더 위조,
사용 중지·삭제·복구와 서비스 재시작 후 SQLite 정책 복원을 검사한다.
시험용 DB·CA·프로세스만 사용하며 설치된 서비스와 OS 인증서 저장소는 변경하지 않는다.
인터페이스를 자동으로 선택할 수 없으면 `--peer-address <테스트-머신-IP>`로 지정한다.
루프백만 허용된 환경에서는 실제 원격 연결 검증을 수행할 수 없어 명시적으로 실패한다.

`Verify trusted proxies` GitHub Actions는 Linux·Windows의 실제 CLI 시험, 원격·로컬
Caddy 회귀 시험 및 Linux amd64/arm64와 Windows amd64 빌드를 실행한다.
