package access

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spawnpoint/internal/requesttransport"
)

const (
	proxyCLIChallengeTTL  = 2 * time.Minute
	maxProxyCLIChallenges = 128
)

// ProxyCLIInfo authenticates a running service to a privileged local CLI before
// the CLI signs an operation. Every field, including paths, is covered by Proof.
// The persistent local key is distinct from the one-time bootstrap token and is
// never sent over HTTP. Possession of that protected key is the server's authority
// check; the command-line program separately requires OS administrator elevation.
type ProxyCLIInfo struct {
	KeyPath   string `json:"key_path"`
	DBPath    string `json:"db_path"`
	Nonce     string `json:"nonce"`
	Challenge string `json:"challenge"`
	Revision  int64  `json:"revision"`
	ExpiresAt int64  `json:"expires_at"`
	Proof     string `json:"server_proof,omitempty"`
}

type ProxyCLICommand struct {
	Action       string  `json:"action"`
	ID           string  `json:"id,omitempty"`
	MatchAddress string  `json:"match_address,omitempty"`
	Name         *string `json:"name,omitempty"`
	Address      *string `json:"address,omitempty"`
	Enabled      *bool   `json:"enabled,omitempty"`
	Nonce        string  `json:"nonce"`
	Challenge    string  `json:"challenge"`
	Revision     int64   `json:"revision"`
	Proof        string  `json:"proof,omitempty"`
}

type ProxyCLIResult struct {
	OK           bool           `json:"ok"`
	Revision     int64          `json:"revision"`
	Proxies      []TrustedProxy `json:"proxies"`
	Proxy        *TrustedProxy  `json:"proxy,omitempty"`
	LoopbackMode string         `json:"loopback_mode"`
}

type proxyCLIChallenge struct {
	nonce     string
	revision  int64
	expiresAt int64
}

func proxyCLIMAC(secret, purpose string, payload []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte("spawnpoint-local-proxy-cli-v1\x00" + purpose + "\x00"))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func ProxyCLIServerProof(secret string, info ProxyCLIInfo) string {
	info.Proof = ""
	b, _ := json.Marshal(info)
	return proxyCLIMAC(secret, "server", b)
}

func ProxyCLICommandProof(secret string, command ProxyCLICommand) string {
	command.Proof = ""
	b, _ := json.Marshal(command)
	return proxyCLIMAC(secret, "command", b)
}

func (m *Manager) loadProxyCLIKey() error {
	path, err := filepath.Abs(m.proxyCLIPath)
	if err != nil {
		return fmt.Errorf("로컬 CLI 키 경로 확인 실패: %w", err)
	}
	m.proxyCLIPath = path
	st, err := os.Lstat(path)
	if err == nil {
		if !st.Mode().IsRegular() || st.Size() > 256 {
			return errors.New("로컬 CLI 키는 256바이트 이하의 보호된 일반 파일이어야 합니다")
		}
		f, err := openSetupToken(path, false)
		if err != nil {
			return fmt.Errorf("로컬 CLI 키 파일의 소유자와 접근 권한을 확인하세요: %w", err)
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !opened.Mode().IsRegular() || opened.Size() > 256 {
			return errors.New("로컬 CLI 키 파일 형식을 확인하지 못했습니다")
		}
		b, err := io.ReadAll(io.LimitReader(f, 257))
		if err != nil {
			return fmt.Errorf("로컬 CLI 키 읽기 실패: %w", err)
		}
		key := strings.TrimSpace(string(b))
		decoded, err := base64.RawURLEncoding.DecodeString(key)
		if len(b) > 256 || err != nil || len(decoded) != 32 {
			return errors.New("로컬 CLI 키 파일이 손상되었습니다. 원래 키 파일을 복구한 뒤 서비스를 다시 시작하세요")
		}
		m.proxyCLIKey = key
		return nil
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("로컬 CLI 키 파일 확인 실패: %w", err)
	}
	key, err := randomToken()
	if err != nil {
		return fmt.Errorf("로컬 CLI 키 생성 실패: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("로컬 CLI 키 디렉터리 확인 실패: %w", err)
	}
	f, err := openSetupToken(path, true)
	if err != nil {
		return fmt.Errorf("로컬 CLI 키 생성 실패. 데이터베이스 디렉터리의 쓰기 권한을 확인하세요: %w", err)
	}
	_, err = f.WriteString(key + "\n")
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return fmt.Errorf("로컬 CLI 키 저장 실패: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("로컬 CLI 키 저장 실패: %w", closeErr)
	}
	m.proxyCLIKey = key
	return nil
}

// This route cannot inherit trust from a registered proxy or a browser session.
// Require the actual socket peer, a local Host and absence (not merely empty
// values) of forwarding, browser-origin and application credential headers.
func proxyCLILocalRequest(r *http.Request) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().IsLoopback() || !localRequest(r) {
		return false
	}
	for name := range r.Header {
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "sec-fetch-") || strings.HasPrefix(name, "x-forwarded-") {
			return false
		}
		switch name {
		case "forwarded", "origin", "referer", "cookie", "authorization":
			return false
		}
	}
	return true
}

func (m *Manager) proxyCLIAvailable(w http.ResponseWriter) bool {
	if m.proxyCLIKey != "" {
		return true
	}
	msg := "서버의 로컬 CLI 키를 사용할 수 없습니다"
	if m.proxyCLIError != "" {
		msg += ": " + m.proxyCLIError
	}
	fail(w, 503, msg)
	return false
}

func (m *Manager) proxyCLIInfo(w http.ResponseWriter, r *http.Request) {
	if !proxyCLILocalRequest(r) {
		fail(w, 403, "프록시 CLI는 SpawnPoint 서버에 직접 연결한 로컬 명령에서만 사용할 수 있습니다")
		return
	}
	if r.Method != http.MethodGet {
		fail(w, 405, "GET 요청이 필요합니다")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) != 1 || len(query["nonce"]) != 1 || !validSetupNonce(query.Get("nonce")) {
		fail(w, 400, "유효한 CLI nonce가 필요합니다")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.proxyCLIAvailable(w) {
		return
	}
	now := m.now().Unix()
	for challenge, issued := range m.proxyCLIChallenges {
		if now >= issued.expiresAt {
			delete(m.proxyCLIChallenges, challenge)
		}
	}
	if len(m.proxyCLIChallenges) >= maxProxyCLIChallenges {
		fail(w, 429, "진행 중인 로컬 CLI 요청이 너무 많습니다. 2분 후 다시 실행하세요")
		return
	}
	nonce := make([]byte, 32)
	if _, err = rand.Read(nonce); err != nil {
		fail(w, 503, "CLI 인증 요청을 준비하지 못했습니다")
		return
	}
	info := ProxyCLIInfo{KeyPath: m.proxyCLIPath, DBPath: strings.TrimSuffix(m.proxyCLIPath, ".local-admin-key"), Nonce: query.Get("nonce"), Challenge: hex.EncodeToString(nonce), Revision: m.revision, ExpiresAt: now + int64(proxyCLIChallengeTTL/time.Second)}
	info.Proof = ProxyCLIServerProof(m.proxyCLIKey, info)
	if m.proxyCLIChallenges == nil {
		m.proxyCLIChallenges = make(map[string]proxyCLIChallenge)
	}
	m.proxyCLIChallenges[info.Challenge] = proxyCLIChallenge{nonce: info.Nonce, revision: info.Revision, expiresAt: info.ExpiresAt}
	send(w, 200, info)
}

func (m *Manager) proxyCLIAction(w http.ResponseWriter, r *http.Request) {
	if !proxyCLILocalRequest(r) {
		fail(w, 403, "프록시 CLI는 SpawnPoint 서버에 직접 연결한 로컬 명령에서만 사용할 수 있습니다")
		return
	}
	if r.Method != http.MethodPost {
		fail(w, 405, "POST 요청이 필요합니다")
		return
	}
	var in ProxyCLICommand
	if err := readJSON(w, r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.URL.RawQuery != "" {
		fail(w, 400, "CLI 명령은 JSON 본문으로 전달하세요")
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.proxyCLIAvailable(w) {
		return
	}
	issued, exists := m.proxyCLIChallenges[in.Challenge]
	if !exists || m.now().Unix() >= issued.expiresAt || in.Nonce != issued.nonce || in.Revision != issued.revision || !sameSecret(in.Proof, ProxyCLICommandProof(m.proxyCLIKey, in)) {
		fail(w, 403, "로컬 CLI 인증이 유효하지 않거나 만료되었습니다. 명령을 다시 실행하세요")
		return
	}
	// Only an authentic command consumes a challenge. A valid command gets one
	// attempt, including validation, conflict and storage failures.
	delete(m.proxyCLIChallenges, in.Challenge)
	if in.Revision != m.revision {
		fail(w, 409, "설정이 다른 요청에서 변경되었습니다. proxy list로 확인한 뒤 명령을 다시 실행하세요")
		return
	}
	if in.Action == "list" {
		if in.ID != "" || in.MatchAddress != "" || in.Name != nil || in.Address != nil || in.Enabled != nil {
			fail(w, 400, "list 명령에는 변경 옵션이나 선택자를 사용할 수 없습니다")
			return
		}
		m.proxyCLIResult(w, nil)
		return
	}
	next, err := cloneState(m.state)
	if err != nil {
		fail(w, 503, "프록시 변경을 준비하지 못했습니다")
		return
	}
	adminInput, selected, err := proxyCLIAdminInput(&next, in)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	action, target, detail, err := applyProxyAdmin(&next, adminInput)
	if err == nil {
		err = validateState(&next)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err = m.commit(next, "local-cli", action, target, "서버 로컬 CLI · "+detail); err != nil {
		if errors.Is(err, ErrConflict) {
			fail(w, 409, "설정이 다른 요청에서 변경되었습니다. proxy list로 확인한 뒤 명령을 다시 실행하세요")
		} else {
			fail(w, 503, "프록시 설정과 감사 로그를 저장하지 못했습니다. 변경은 적용되지 않았습니다")
		}
		return
	}
	if in.Action == "add" {
		selected = m.state.TrustedProxies[len(m.state.TrustedProxies)-1]
	} else if in.Action != "remove" {
		for _, proxy := range m.state.TrustedProxies {
			if proxy.ID == selected.ID {
				selected = proxy
				break
			}
		}
	}
	m.proxyCLIResult(w, &selected)
}

func (m *Manager) proxyCLIResult(w http.ResponseWriter, selected *TrustedProxy) {
	proxies := append([]TrustedProxy{}, m.state.TrustedProxies...)
	send(w, 200, ProxyCLIResult{OK: true, Revision: m.revision, Proxies: proxies, Proxy: selected, LoopbackMode: requesttransport.LoopbackMode()})
}

// Build the same mutation used by the web administrator. Selectors identify a
// canonical registered entry, not any network that happens to contain an IP.
func proxyCLIAdminInput(s *State, in ProxyCLICommand) (AdminInput, TrustedProxy, error) {
	bad := func(message string) (AdminInput, TrustedProxy, error) {
		return AdminInput{}, TrustedProxy{}, errors.New(message)
	}
	if in.Action == "add" {
		if in.ID != "" || in.MatchAddress != "" || in.Name == nil || in.Address == nil {
			return bad("add 명령에는 이름과 주소가 필요하며 선택자는 사용할 수 없습니다")
		}
		proxy := TrustedProxy{Name: *in.Name, Address: *in.Address, Enabled: true}
		if in.Enabled != nil {
			proxy.Enabled = *in.Enabled
		}
		return AdminInput{Action: "proxy.upsert", Proxy: &proxy}, proxy, nil
	}
	if in.Action != "update" && in.Action != "enable" && in.Action != "disable" && in.Action != "remove" {
		return bad("지원하지 않는 프록시 CLI 명령입니다")
	}
	if (in.ID == "") == (in.MatchAddress == "") {
		return bad("프록시 ID 또는 등록 주소 중 하나만 선택하세요")
	}
	if in.Action != "update" && (in.Name != nil || in.Address != nil || in.Enabled != nil) {
		return bad("이 명령에는 변경 옵션을 사용할 수 없습니다")
	}
	if in.Action == "update" && in.Name == nil && in.Address == nil && in.Enabled == nil {
		return bad("변경할 이름, 주소 또는 활성화 상태를 지정하세요")
	}
	if in.MatchAddress != "" {
		canonical, _, err := parseProxyAddress(in.MatchAddress)
		if err != nil {
			return AdminInput{}, TrustedProxy{}, err
		}
		in.MatchAddress = canonical
	}
	for _, old := range s.TrustedProxies {
		if (in.ID != "" && old.ID == in.ID) || (in.MatchAddress != "" && old.Address == in.MatchAddress) {
			if in.Action == "remove" {
				return AdminInput{Action: "proxy.delete", ID: old.ID}, old, nil
			}
			proxy := old
			if in.Name != nil {
				proxy.Name = *in.Name
			}
			if in.Address != nil {
				proxy.Address = *in.Address
			}
			if in.Enabled != nil {
				proxy.Enabled = *in.Enabled
			}
			if in.Action == "enable" || in.Action == "disable" {
				proxy.Enabled = in.Action == "enable"
			}
			return AdminInput{Action: "proxy.upsert", Proxy: &proxy}, proxy, nil
		}
	}
	return bad("선택한 프록시가 없습니다. proxy list로 등록된 ID와 주소를 확인하세요")
}
