package app

import (
	"net/netip"
	"testing"
)

func TestPushBoundary(t *testing.T) {
	for _, s := range []string{"http://example.com/push", "https://127.0.0.1/push", "https://[::1]/", "https://10.1.1.1/", "https://user:pass@example.com/", "https://example.com:8443/", "https://example.com/#fragment", "https://service.local/"} {
		if validEndpoint(s) {
			t.Errorf("accepted %s", s)
		}
	}
	if !validEndpoint("https://web.push.apple.com/Qtest") {
		t.Fatal("valid push rejected")
	}
	for _, s := range []string{"::ffff:127.0.0.1", "169.254.169.254", "100.64.1.1", "2001:db8::1", "fc00::1", "64:ff9b::7f00:1"} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Errorf("accepted address %s", s)
		}
	}
}
