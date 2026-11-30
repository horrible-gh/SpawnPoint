package access

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

const maxTrustedProxies = 128

// These addresses cannot identify an administratively registered remote
// unicast proxy. Excluding overlaps also prevents a broad CIDR from silently
// incorporating the separately controlled loopback policy.
var reservedProxyRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/32"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("ff00::/8"),
	// IPv4-mapped inputs are converted to IPv4 before this check. A wider
	// IPv6 range crossing this block would otherwise have ambiguous meaning.
	netip.MustParsePrefix("::ffff:0:0/96"),
}

func parseProxyAddress(raw string) (string, netip.Prefix, error) {
	bad := func(message string) (string, netip.Prefix, error) {
		return "", netip.Prefix{}, errors.New(message)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 128 {
		return bad("프록시의 IP 주소 또는 CIDR을 입력하세요")
	}
	var prefix netip.Prefix
	if strings.Contains(raw, "/") {
		var err error
		prefix, err = netip.ParsePrefix(raw)
		if err != nil {
			return bad("올바른 IPv4·IPv6 주소 또는 CIDR을 입력하세요. 호스트 이름과 포트는 사용할 수 없습니다")
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return bad("IPv4 매핑 주소는 /96 이상 범위로 입력하세요")
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
	} else {
		address, err := netip.ParseAddr(raw)
		if err != nil || address.Zone() != "" {
			return bad("올바른 IPv4·IPv6 주소 또는 CIDR을 입력하세요. 호스트 이름과 포트는 사용할 수 없습니다")
		}
		address = address.Unmap()
		prefix = netip.PrefixFrom(address, address.BitLen())
	}
	prefix = prefix.Masked()
	if prefix.Bits() == 0 {
		return bad("모든 주소를 신뢰하는 /0 범위는 사용할 수 없습니다")
	}
	for _, reserved := range reservedProxyRanges {
		if prefix.Overlaps(reserved) {
			return bad("루프백·미지정·멀티캐스트 주소를 포함하는 범위는 등록할 수 없습니다. 실제 프록시 주소를 입력하세요")
		}
	}
	canonical := prefix.String()
	if prefix.Bits() == prefix.Addr().BitLen() {
		canonical = prefix.Addr().String()
	}
	return canonical, prefix, nil
}

func validateTrustedProxies(proxies []TrustedProxy) error {
	if len(proxies) > maxTrustedProxies {
		return fmt.Errorf("신뢰 프록시는 최대 %d개까지 등록할 수 있습니다", maxTrustedProxies)
	}
	ids := map[string]bool{}
	addresses := map[string]bool{}
	for _, proxy := range proxies {
		if proxy.ID == "" || !textOK(proxy.ID, 64) || ids[proxy.ID] || strings.TrimSpace(proxy.Name) == "" || !textOK(proxy.Name, 128) {
			return errors.New("프록시 ID와 이름을 확인하세요")
		}
		canonical, _, err := parseProxyAddress(proxy.Address)
		if err != nil {
			return err
		}
		if canonical != proxy.Address {
			return errors.New("프록시 주소가 표준 IP·CIDR 표기가 아닙니다")
		}
		if addresses[canonical] {
			return errors.New("이미 등록된 프록시 주소입니다")
		}
		ids[proxy.ID] = true
		addresses[canonical] = true
	}
	return nil
}

func proxyPrefixes(proxies []TrustedProxy) ([]netip.Prefix, error) {
	peers := make([]netip.Prefix, 0, len(proxies))
	for _, proxy := range proxies {
		_, prefix, err := parseProxyAddress(proxy.Address)
		if err != nil {
			return nil, err
		}
		if proxy.Enabled {
			peers = append(peers, prefix)
		}
	}
	return peers, nil
}

func proxySummary(proxy TrustedProxy) string {
	state := "사용 중지"
	if proxy.Enabled {
		state = "허용"
	}
	return proxy.Name + " · " + proxy.Address + " · " + state
}

func applyProxyAdmin(s *State, in AdminInput) (action, target, detail string, err error) {
	if in.Action == "proxy.delete" {
		for i, proxy := range s.TrustedProxies {
			if proxy.ID == in.ID {
				s.TrustedProxies = append(s.TrustedProxies[:i], s.TrustedProxies[i+1:]...)
				return "신뢰 프록시 삭제", proxy.Name, proxySummary(proxy), nil
			}
		}
		return "", "", "", errors.New("프록시가 없습니다")
	}
	if in.Proxy == nil {
		return "", "", "", errors.New("프록시 정보가 필요합니다")
	}
	proxy := *in.Proxy
	proxy.Name = strings.TrimSpace(proxy.Name)
	proxy.Address, _, err = parseProxyAddress(proxy.Address)
	if err != nil {
		return "", "", "", err
	}
	if proxy.ID == "" {
		proxy.ID = newID("proxy-")
		s.TrustedProxies = append(s.TrustedProxies, proxy)
		return "신뢰 프록시 추가", proxy.Name, proxySummary(proxy), nil
	}
	for i, old := range s.TrustedProxies {
		if old.ID == proxy.ID {
			s.TrustedProxies[i] = proxy
			return "신뢰 프록시 변경", proxy.Name, proxySummary(old) + " → " + proxySummary(proxy), nil
		}
	}
	return "", "", "", errors.New("프록시가 없습니다")
}
