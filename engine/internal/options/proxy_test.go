package options

import (
	"os"
	"testing"
)

func TestNormalizeProxyURLPrefixesPlainHost(t *testing.T) {
	got := NormalizeProxyURL("proxy.example.test:8080")
	want := "http://proxy.example.test:8080"
	if got != want {
		t.Fatalf("NormalizeProxyURL = %q, want %q", got, want)
	}
}

func TestNormalizeProxyURLKeepsScheme(t *testing.T) {
	got := NormalizeProxyURL("socks5://127.0.0.1:7890")
	want := "socks5://127.0.0.1:7890"
	if got != want {
		t.Fatalf("NormalizeProxyURL = %q, want %q", got, want)
	}
}

func TestProxyEnvironmentUsesExplicitProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://env-proxy.example.test:8080")

	env := EnvironMap(proxyEnvironment("127.0.0.1:7890", os.Environ()))
	want := "http://127.0.0.1:7890"
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if env[key] != want {
			t.Fatalf("%s = %q, want %q", key, env[key], want)
		}
	}
}

func TestProxyEnvironmentClearsProxyWhenEmpty(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://env-proxy.example.test:8080")
	t.Setenv("https_proxy", "http://env-proxy.example.test:8080")

	env := EnvironMap(proxyEnvironment("", os.Environ()))
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if env[key] != "" {
			t.Fatalf("%s = %q, want empty", key, env[key])
		}
	}
}
