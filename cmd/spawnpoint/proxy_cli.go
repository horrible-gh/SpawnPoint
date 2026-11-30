package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"spawnpoint/internal/access"
	"spawnpoint/internal/config"
)

const proxyCLIUsage = `사용법: spawnpoint proxy <명령> [옵션]

  list    [--json]                         등록된 프록시 조회
  add     --name 이름 --address IP/CIDR    프록시 추가 (기본 활성)
          [--disabled]                    비활성 상태로 추가
  update  --id ID [--name 이름] [--address IP/CIDR]
                                          이름 또는 주소 수정
  enable  (--id ID | --address IP/CIDR)     활성화
  disable (--id ID | --address IP/CIDR)     비활성화
  remove  (--id ID | --address IP/CIDR)     삭제

공통 옵션: --url http://127.0.0.1:7527, --help
실행 중인 SpawnPoint 서버에서 sudo 또는 관리자 권한으로 실행하세요.
주소에는 Caddy 등 프록시 서버의 실제 출발지 IP를 입력하세요.
변경은 GUI와 같은 DB에 저장되고 재시작 없이 즉시 적용됩니다.
`

type proxyInvocation struct {
	target  *url.URL
	command access.ProxyCLICommand
	json    bool
}

type proxyCLIResult struct {
	OK           bool                  `json:"ok"`
	Revision     int64                 `json:"revision"`
	Proxies      []access.TrustedProxy `json:"proxies"`
	Proxy        *access.TrustedProxy  `json:"proxy,omitempty"`
	LoopbackMode string                `json:"loopback_mode"`
	Error        *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func proxyCommand(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "proxy" {
		return 0, false
	}
	if err := runProxyCommand(args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "SpawnPoint:", err)
		return 1, true
	}
	return 0, true
}

func runProxyCommand(args []string, out, errOut io.Writer) error {
	invocation, err := parseProxyCommand(args, out, errOut)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = requireSetupAdmin(); err != nil {
		switch runtime.GOOS {
		case "linux":
			return errors.New("프록시 관리는 서버 로컬에서 sudo ./spawnpoint proxy <명령>으로 실행하세요")
		case "windows":
			return errors.New("프록시 관리는 서버 로컬의 관리자 권한 PowerShell에서 .\\spawnpoint.exe proxy <명령>으로 실행하세요")
		default:
			return errors.New("로컬 프록시 관리 CLI는 Windows/Linux 서버에서 지원합니다")
		}
	}
	return executeProxyCommand(invocation, out)
}

func parseProxyCommand(args []string, out, errOut io.Writer) (proxyInvocation, error) {
	var invocation proxyInvocation
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		fmt.Fprint(out, proxyCLIUsage)
		return invocation, flag.ErrHelp
	}
	action := args[0]
	switch action {
	case "list", "add", "update", "enable", "disable", "remove":
	default:
		return invocation, errors.New("지원 명령: proxy list, add, update, enable, disable, remove (--help로 사용법 확인)")
	}
	port := config.DefaultPort
	if value, err := strconv.Atoi(os.Getenv(config.EnvPort)); err == nil && value > 0 && value < 65536 {
		port = value
	}
	flags := flag.NewFlagSet("proxy "+action, flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.Usage = func() { fmt.Fprint(out, proxyCLIUsage) }
	target := flags.String("url", fmt.Sprintf("http://127.0.0.1:%d", port), "실행 중인 서버의 로컬 주소")
	var id, name, address string
	var disabled bool
	switch action {
	case "list":
		flags.BoolVar(&invocation.json, "json", false, "JSON 출력")
	case "add":
		flags.StringVar(&name, "name", "", "프록시 이름")
		flags.StringVar(&address, "address", "", "프록시 IP 또는 CIDR")
		flags.BoolVar(&disabled, "disabled", false, "비활성 상태로 추가")
	case "update":
		flags.StringVar(&id, "id", "", "수정할 프록시 ID")
		flags.StringVar(&name, "name", "", "새 이름")
		flags.StringVar(&address, "address", "", "새 IP 또는 CIDR")
	default:
		flags.StringVar(&id, "id", "", "대상 프록시 ID")
		flags.StringVar(&address, "address", "", "대상 프록시 IP 또는 CIDR")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return invocation, err
	}
	if flags.NArg() != 0 {
		return invocation, errors.New("알 수 없는 인수가 있습니다. 옵션 이름과 값을 확인하세요 (--help)")
	}
	var err error
	invocation.target, err = localSetupURL(*target)
	if err != nil {
		return invocation, errors.New("--url은 SpawnPoint 서버의 localhost/127.0.0.1/[::1] HTTP 또는 HTTPS 주소여야 합니다. 경로·사용자 정보·쿼리는 지정할 수 없습니다")
	}
	provided := map[string]bool{}
	flags.Visit(func(value *flag.Flag) { provided[value.Name] = true })
	id, name, address = strings.TrimSpace(id), strings.TrimSpace(name), strings.TrimSpace(address)
	command := access.ProxyCLICommand{Action: action}
	switch action {
	case "add":
		if name == "" || address == "" {
			return invocation, errors.New("proxy add에는 --name 이름과 --address IP/CIDR이 필요합니다")
		}
		enabled := !disabled
		command.Name, command.Address, command.Enabled = &name, &address, &enabled
	case "update":
		if id == "" || !provided["name"] && !provided["address"] {
			return invocation, errors.New("proxy update에는 --id와 수정할 --name 또는 --address가 필요합니다 (ID 조회: proxy list)")
		}
		command.ID = id
		if provided["name"] {
			if name == "" {
				return invocation, errors.New("프록시 이름은 비워 둘 수 없습니다")
			}
			command.Name = &name
		}
		if provided["address"] {
			if address == "" {
				return invocation, errors.New("프록시 주소는 비워 둘 수 없습니다")
			}
			command.Address = &address
		}
	case "enable", "disable", "remove":
		if (id == "") == (address == "") {
			return invocation, errors.New("대상은 --id 또는 --address 중 하나만 지정하세요")
		}
		command.ID, command.MatchAddress = id, address
	}
	invocation.command = command
	return invocation, nil
}

// executeProxyCommand never guesses a database location or opens SQLite. The
// running server proves possession of its protected local key before receiving
// an operation, and applies the operation through its existing policy writer.
func executeProxyCommand(invocation proxyInvocation, out io.Writer) error {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("프록시 관리 CLI는 리다이렉트를 따르지 않습니다")
		}}
	nonceBytes := make([]byte, 32)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	nonce := hex.EncodeToString(nonceBytes)
	base := invocation.target.String()
	response, err := client.Get(base + "/auth/proxy-cli-info?nonce=" + nonce)
	if err != nil {
		return fmt.Errorf("실행 중인 SpawnPoint에 연결하지 못했습니다 (%s). 서버를 시작하거나 --url로 실제 포트를 지정하세요: %w", base, err)
	}
	info := access.ProxyCLIInfo{}
	if err = readProxyResponse(response, &info); err != nil {
		return err
	}
	if info.Nonce != nonce || !validProxyNonce(info.Challenge) || info.Revision < 1 || info.ExpiresAt <= time.Now().Unix() ||
		!filepath.IsAbs(info.KeyPath) || !filepath.IsAbs(info.DBPath) || info.KeyPath != info.DBPath+".local-admin-key" {
		return errors.New("서버의 로컬 관리 정보를 확인하지 못했습니다. 프록시 관리 CLI를 지원하는 최신 실행파일인지 확인하세요")
	}
	keyFile, err := openLocalSetupToken(info.KeyPath)
	if err != nil {
		return fmt.Errorf("로컬 관리 키를 읽지 못했습니다 (%s). 서버의 파일 권한과 관리자 권한을 확인하세요: %w", info.KeyPath, err)
	}
	raw, err := io.ReadAll(io.LimitReader(keyFile, 257))
	keyFile.Close()
	if err != nil {
		return fmt.Errorf("로컬 관리 키 읽기 실패: %w", err)
	}
	secret := strings.TrimSpace(string(raw))
	oversized := len(raw) > 256
	clear(raw)
	decodedKey, decodeErr := base64.RawURLEncoding.DecodeString(secret)
	validKey := decodeErr == nil && len(decodedKey) == 32 && !oversized
	clear(decodedKey)
	if !validKey || !hmac.Equal([]byte(info.Proof), []byte(access.ProxyCLIServerProof(secret, info))) {
		return errors.New("서버와 로컬 관리 키가 일치하지 않습니다. 프록시 설정을 전송하지 않았습니다")
	}
	command := invocation.command
	command.Nonce, command.Challenge, command.Revision = nonce, info.Challenge, info.Revision
	command.Proof = access.ProxyCLICommandProof(secret, command)
	body, err := json.Marshal(command)
	if err != nil {
		return err
	}
	response, err = client.Post(base+"/auth/proxy-cli", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("요청 결과를 받지 못했습니다. 재실행 전에 proxy list로 현재 상태를 확인하세요: %w", err)
	}
	var result proxyCLIResult
	if err = readProxyResponse(response, &result); err != nil {
		return err
	}
	if !result.OK {
		return errors.New("프록시 관리 결과를 확인하지 못했습니다. proxy list로 현재 상태를 확인하세요")
	}
	return printProxyResult(invocation, result, out)
}

func validProxyNonce(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func readProxyResponse(response *http.Response, destination any) error {
	defer response.Body.Close()
	// A valid policy can contain 128 proxies with 128-byte names. JSON escaping
	// can expand each name byte sixfold, and mutation results include the list.
	const limit = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(raw) > limit {
		return errors.New("로컬 CLI 응답을 읽지 못했습니다. proxy list로 현재 상태를 확인하세요")
	}
	if response.StatusCode != http.StatusOK {
		var result proxyCLIResult
		_ = json.Unmarshal(raw, &result)
		if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusMethodNotAllowed {
			return errors.New("실행 중인 서버가 프록시 관리 CLI를 지원하지 않습니다. 새 실행파일로 서비스부터 업데이트하세요")
		}
		if response.StatusCode == http.StatusConflict {
			return errors.New("다른 요청이 프록시 설정을 변경했습니다. proxy list로 확인한 후 다시 실행하세요. 자동으로 덮어쓰지 않았습니다")
		}
		if result.Error != nil && result.Error.Message != "" {
			return fmt.Errorf("프록시 관리 요청 거부 (HTTP %d): %s", response.StatusCode, result.Error.Message)
		}
		return fmt.Errorf("서버가 프록시 관리 요청을 거절했습니다 (HTTP %d). 최신 실행파일과 서버 로컬 접속 여부를 확인하세요", response.StatusCode)
	}
	if err = json.Unmarshal(raw, destination); err != nil {
		return errors.New("로컬 CLI 응답 형식이 올바르지 않습니다. 실행 중인 서버의 버전을 확인하세요")
	}
	return nil
}

func printProxyResult(invocation proxyInvocation, result proxyCLIResult, out io.Writer) error {
	if invocation.json {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	if invocation.command.Action != "list" {
		verb := map[string]string{"add": "추가", "update": "수정", "enable": "활성화", "disable": "비활성화", "remove": "삭제"}[invocation.command.Action]
		if _, err := fmt.Fprintf(out, "프록시 %s 완료. 재시작 없이 즉시 적용했습니다. (revision %d)\n", verb, result.Revision); err != nil {
			return err
		}
		if result.Proxy != nil {
			_, err := fmt.Fprintf(out, "ID: %s\nName: %q\nAddress: %s\nEnabled: %t\n", result.Proxy.ID, result.Proxy.Name, result.Proxy.Address, result.Proxy.Enabled)
			return err
		}
		return nil
	}
	writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tNAME\tADDRESS\tENABLED")
	for _, proxy := range result.Proxies {
		// %q keeps untrusted names from injecting terminal control characters.
		fmt.Fprintf(writer, "%s\t%q\t%s\t%t\n", proxy.ID, proxy.Name, proxy.Address, proxy.Enabled)
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "Remote proxies: %d\nLoopback policy: %s\nRevision: %d\n", len(result.Proxies), result.LoopbackMode, result.Revision)
	return err
}
