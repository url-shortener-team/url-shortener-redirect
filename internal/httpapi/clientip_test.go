package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	tests := []struct {
		name    string
		remote  string
		xff     []string
		trusted []netip.Prefix
		want    string
	}{
		{"no proxies configured ignores header", "203.0.113.7:5000", []string{"1.2.3.4"}, nil, "203.0.113.7"},
		{"untrusted peer ignores header", "203.0.113.7:5000", []string{"1.2.3.4"}, trusted, "203.0.113.7"},
		{"trusted proxy, single hop", "10.0.0.2:5000", []string{"198.51.100.9"}, trusted, "198.51.100.9"},
		{"spoofed left entry is ignored", "10.0.0.2:5000", []string{"6.6.6.6, 198.51.100.9"}, trusted, "198.51.100.9"},
		{"chain of trusted proxies", "10.0.0.2:5000", []string{"198.51.100.9, 10.0.0.5", "10.0.0.3"}, trusted, "198.51.100.9"},
		{"all hops trusted", "10.0.0.2:5000", []string{"10.0.0.9"}, trusted, "10.0.0.9"},
		{"no header from trusted proxy", "10.0.0.2:5000", nil, trusted, "10.0.0.2"},
		{"malformed hop stops the chain", "10.0.0.2:5000", []string{"198.51.100.9, garbage"}, trusted, "10.0.0.2"},
		{"ipv6 peer", "[::1]:5000", []string{"2001:db8::1"}, trusted, "2001:db8::1"},
		{"ipv4-mapped ipv6", "[::ffff:203.0.113.7]:5000", nil, nil, "203.0.113.7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/x", nil)
			r.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := clientIP(r, tt.trusted); got.String() != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestClientIPInvalidRemote(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.RemoteAddr = "not-an-ip"
	if got := clientIP(r, nil); got.IsValid() {
		t.Fatalf("expected invalid addr, got %s", got)
	}
}
