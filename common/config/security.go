package config

import (
	"errors"
	"net/netip"
	"strings"
)

func TrustedProxies(value string) ([]string, error) {
	var proxies []string
	for _, part := range strings.Split(value, ",") {
		address := strings.TrimSpace(part)
		if address == "" {
			continue
		}
		if ip, err := netip.ParseAddr(address); err == nil && ip.Zone() == "" && !ip.IsUnspecified() {
			proxies = append(proxies, address)
			continue
		}
		if subnet, err := netip.ParsePrefix(address); err != nil || subnet.Bits() == 0 {
			return nil, errors.New("TRUSTED_PROXIES must list trusted proxy IPs or CIDRs")
		}
		proxies = append(proxies, address)
	}
	return proxies, nil
}

func ValidateSecurity() error {
	if len(strings.TrimSpace(SessionSecret)) < 32 {
		return errors.New("SESSION_SECRET must contain at least 32 random bytes")
	}
	if OAuthLoginSecret != "" && (len(strings.TrimSpace(OAuthLoginSecret)) < 32 || OAuthLoginSecret == SessionSecret) {
		return errors.New("OAUTH_LOGIN_SECRET must be independent and at least 32 bytes")
	}
	return nil
}
