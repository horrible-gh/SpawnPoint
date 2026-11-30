# 신뢰 프록시 설정

다른 서버의 Caddy에서 HTTPS를 종료하고 SpawnPoint에 HTTP로 전달할 때 사용한다.
등록 대상은 **Caddy 서버가 SpawnPoint에 연결할 때 사용하는 IP**다.
SpawnPoint 서버 IP, 접속하는 Mac의 IP, 브라우저 도메인을 입력하는 항목이 아니다.

## 최초 등록

아직 프록시가 등록되지 않아 HTTPS 로그인도 거절되는 경우, SSH 터널로 먼저
SpawnPoint의 localhost에 접속한다. Mac 터미널의 예:

```sh
ssh -N -L 17527:127.0.0.1:7527 sjm@<SpawnPoint-서버-IP>
```

`<SpawnPoint-서버-IP>`는 실제 서버 주소로 바꾼다. 터미널을 열어 둔 채 브라우저에서
`http://localhost:17527`에 접속하고 기존 관리자 계정으로 로그인한다.
17527은 Mac 측 임시 포트이며 SpawnPoint의 서비스 포트를 변경하지 않는다.

1. **관리자 → 인증·보안 → 신뢰 프록시**를 연다.
2. **프록시 추가**에서 이름(예: 스토리지 서버)과 Caddy 서버의 IP를 입력한다.
3. 사용 여부를 켜고 저장한다. 비밀번호 재확인 창이 나오면 현재 관리자 비밀번호를 입력한다.
4. 새 탭에서 기존 HTTPS 주소로 접속해 로그인한다.

새 프록시 설정은 저장 직후 적용된다. 환경변수 편집이나 서비스 재시작은 필요 없다.
프록시 서버 자체의 IP가 바뀌면 이 화면에서 주소를 수정한다.

## Caddy 예시

아래의 `192.0.2.20`은 설명용 SpawnPoint 서버 주소다. 실제 주소로 교체한다.
이 주소와 별도로, 위 관리자 화면에는 **Caddy 서버의 주소**를 등록한다.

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

접속이 막혔을 때는 위 SSH 터널로 localhost에 다시 접속해 항목을 복구한다.
DB를 직접 수정하거나 인증을 해제할 필요가 없다. 프록시 변경은 관리자 세션으로만
가능하고 마지막 비밀번호 확인 후 10분이 지나면 재인증을 요구한다.

서비스 업그레이드는 새 실행파일을 배치하기 위한 1회 재시작이 필요하다.
이후 프록시 추가·수정·삭제에는 재시작이 필요 없다. 사용자·세션·프로세스 데이터와
프록시 정책은 기존 SpawnPoint DB에 함께 저장되므로 같은 DB를 계속 사용한다.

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
go test -race ./internal/requesttransport ./internal/access ./internal/httpapi
python3 -B tools/test-trusted-proxies.py ./spawnpoint --download-caddy
```

마지막 명령은 실제 비루프백 IPv4 인터페이스가 있는 테스트 머신에서 실행한다.
공식 Caddy 릴리스를 체크섬으로 검증해 임시 디렉터리에서 실행하며, TLS
프런트엔드는 localhost에 바인딩하고 HTTP 백엔드에는 실제 비루프백 IP로 연결한다.
등록 전 거부, 등록 직후 HTTPS 로그인·Secure 쿠키, Origin/CSRF, HTTP 헤더 위조,
사용 중지·삭제·복구와 서비스 재시작 후 SQLite 정책 복원을 검사한다.
시험용 DB·CA·프로세스만 사용하며 설치된 서비스와 OS 인증서 저장소는 변경하지 않는다.
인터페이스를 자동으로 선택할 수 없으면 `--peer-address <테스트-머신-IP>`로 지정한다.
루프백만 허용된 환경에서는 실제 원격 연결 검증을 수행할 수 없어 명시적으로 실패한다.

`Verify trusted proxies` GitHub Actions는 이 시험과 기존 로컬 Caddy 회귀 시험,
Linux amd64/arm64 및 Windows amd64 빌드를 실행한다.
