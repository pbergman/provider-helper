package hostinger

import (
	"strings"
	"testing"
)

func TestUserAgent(t *testing.T) {

	var agent = UserAgent{
		Product: "libdns-hostinger",
		Version: "1.2.3",
	}

	// Append, prepend, en out-of-bounds index
	agent.AddComment("caddy-dns-hostinger/0.1.0", -1)
	agent.AddComment("caddy/2.9.1", 0)
	agent.AddComment("+https://github.com", 99)

	if got, want := agent.String(), "libdns-hostinger/1.2.3 (caddy/2.9.1; caddy-dns-hostinger/0.1.0; +https://github.com)"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDefaultUserAgent(t *testing.T) {
	var ua = DefaultUserAgent()

	if !strings.HasPrefix(ua, "libdns-hostinger/") {
		t.Errorf("expected prefix %q, got %q", "libdns-hostinger/", ua)
	}

	if !strings.Contains(ua, "+https://github.com") {
		t.Errorf("expected repository URL in User-Agent, got %q", ua)
	}
}
