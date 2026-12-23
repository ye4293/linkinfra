package outbound

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDestinationPolicy(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "")
	for _, raw := range []string{
		"ftp://8.8.8.8", "http://user@8.8.8.8", "http://8.8.8.8/#fragment", "http://0.0.0.0",
		"http://127.0.0.1", "https://10.1.1.1", "https://172.19.0.2", "http://192.168.22.4",
		"http://169.254.169.254", "http://100.100.100.200", "http://168.63.129.16",
		"http://[::1]", "http://[::ffff:127.0.0.1]", "http://[fc00::2]", "http://[fe80::1%25en0]",
		"http://[64:ff9b::a00:1]", "http://[fd00:ec2::254]", "http://224.0.0.1",
	} {
		require.ErrorIs(t, ValidateURL(context.Background(), raw), ErrBlocked, raw)
	}
	require.NoError(t, ValidateURL(context.Background(), "https://8.8.8.8"))
	require.NoError(t, ValidateURL(context.Background(), "https://[2606:4700:4700::1111]/"))
	t.Setenv("UPSTREAM_ALLOWED_IPS", "10.1.1.1,169.254.169.254,fd00:ec2::254")
	require.NoError(t, ValidateURL(context.Background(), "http://10.1.1.1"))
	require.False(t, allowed("alias.example", netip.MustParseAddr("10.1.1.1")))
	require.Error(t, ValidateURL(context.Background(), "http://169.254.169.254"))
	require.Error(t, ValidateURL(context.Background(), "http://[fd00:ec2::254]"))
}

func TestRejectsMixedDNSAnswers(t *testing.T) {
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("::ffff:10.1.1.1")}, nil
	}
	_, err := resolve(context.Background(), "example.invalid", lookup)
	require.ErrorIs(t, err, ErrBlocked)
}

func TestRedirectCannotCarryUpstreamCredentialsAcrossOrigins(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		http.Redirect(writer, req, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	client := http.Client{Transport: Default}
	response, err := client.Get(source.URL)
	if response != nil {
		response.Body.Close()
	}
	require.ErrorIs(t, err, ErrBlocked)
	require.Zero(t, calls.Load())
}
