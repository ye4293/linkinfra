package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSecurityKeysAreIndependent(t *testing.T) {
	session, oauth := SessionSecret, OAuthLoginSecret
	t.Cleanup(func() { SessionSecret, OAuthLoginSecret = session, oauth })
	SessionSecret, OAuthLoginSecret = "", ""
	require.Error(t, ValidateSecurity())
	SessionSecret = strings.Repeat("test-secret-", 4)
	require.NoError(t, ValidateSecurity())
	OAuthLoginSecret = "too-short"
	require.Error(t, ValidateSecurity())
	OAuthLoginSecret = SessionSecret
	require.Error(t, ValidateSecurity())
}

func TestTrustedProxyConfiguration(t *testing.T) {
	proxies, err := TrustedProxies("")
	require.NoError(t, err)
	require.Nil(t, proxies)
	proxies, err = TrustedProxies("192.0.2.1, 2001:db8::1, 198.51.100.0/24")
	require.NoError(t, err)
	require.Equal(t, []string{"192.0.2.1", "2001:db8::1", "198.51.100.0/24"}, proxies)
	for _, invalid := range []string{"*", "0.0.0.0/0", "::/0", "0.0.0.0", "bad-address"} {
		_, err = TrustedProxies(invalid)
		require.Error(t, err)
	}
}
