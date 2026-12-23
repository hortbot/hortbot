package web

import (
	"testing"

	"gotest.tools/v3/assert"
)

func TestIsAllowedHost(t *testing.T) {
	t.Parallel()

	prod := &App{
		BrandMap: map[string]string{
			"hortbot.com": "HortBot",
			"other.net":   "OtherBot",
		},
	}

	debugApp := &App{
		Debug: true,
	}

	singleDomain := &App{}

	tests := []struct {
		name string
		app  *App
		host string
		want bool
	}{
		{name: "empty", app: prod, host: "", want: false},
		{name: "allowed_domain", app: prod, host: "other.net", want: true},
		{name: "allowed_subdomain", app: prod, host: "www.other.net", want: true},
		{name: "allowed_with_port", app: prod, host: "other.net:8080", want: true},
		{name: "disallowed_domain", app: prod, host: "attacker.example", want: false},
		{name: "userinfo_injection", app: prod, host: "attacker.example@other.net", want: false},
		{name: "path_injection", app: prod, host: "other.net/evil", want: false},
		{name: "query_injection", app: prod, host: "other.net?x=1", want: false},
		{name: "localhost_in_prod", app: prod, host: "localhost:5000", want: false},
		{name: "localhost_in_debug", app: debugApp, host: "localhost:5000", want: true},
		{name: "ipv4_loopback_in_debug", app: debugApp, host: "127.0.0.1:5000", want: true},
		{name: "single_domain_rejects_other", app: singleDomain, host: "other.net", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.app.isAllowedHost(tc.host), tc.want)
		})
	}
}

func TestIsSafeRedirect(t *testing.T) {
	t.Parallel()

	tests := []struct {
		target string
		want   bool
	}{
		{target: "", want: true},
		{target: "/", want: true},
		{target: "/channels/foobar", want: true},
		{target: "/channels/foobar?tab=commands#top", want: true},
		{target: "//evil.example", want: false},
		{target: "//evil.example/path", want: false},
		{target: `/\evil.example`, want: false},
		{target: "https://evil.example", want: false},
		{target: "http://evil.example", want: false},
		{target: "javascript:alert(1)", want: false},
		{target: "relative/path", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.target, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, isSafeRedirect(tc.target), tc.want)
		})
	}
}
