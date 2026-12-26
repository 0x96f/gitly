package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseTrustedProxies(t *testing.T) {
	tp, err := ParseTrustedProxies(" 10.0.0.0/8 , 203.0.113.7,::1, 2001:db8::/32 ")
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}
	for _, ip := range []string{"10.1.2.3", "203.0.113.7", "::1", "2001:db8::5", "::ffff:10.9.9.9"} {
		if !tp.ContainsString(ip) {
			t.Errorf("%s should be trusted", ip)
		}
	}
	for _, ip := range []string{"11.0.0.1", "203.0.113.8", "::2", "2001:db9::1", "garbage", ""} {
		if tp.ContainsString(ip) {
			t.Errorf("%s should not be trusted", ip)
		}
	}

	for _, raw := range []string{"none", "NONE", " None "} {
		tp, err := ParseTrustedProxies(raw)
		if err != nil {
			t.Fatalf("ParseTrustedProxies(%q): %v", raw, err)
		}
		if tp.ContainsString("127.0.0.1") || !tp.Empty() {
			t.Fatalf("%q should trust nothing", raw)
		}
	}

	for _, raw := range []string{"10.0.0.0/33", "not-an-ip", "10.0.0.1, bogus", "fe80::1%eth0", ",", "10.0.0.0/8,,none"} {
		if _, err := ParseTrustedProxies(raw); err == nil {
			t.Errorf("ParseTrustedProxies(%q) should fail", raw)
		}
	}
}

func TestDefaultTrustedProxies(t *testing.T) {
	tp := DefaultTrustedProxies()
	for _, ip := range []string{"127.0.0.1", "127.5.5.5", "::1", "10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1", "fd00::1", "::ffff:192.168.1.1"} {
		if !tp.ContainsString(ip) {
			t.Errorf("%s should be trusted by default", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "172.32.0.1", "2001:4860::1", "169.254.1.1"} {
		if tp.ContainsString(ip) {
			t.Errorf("%s should not be trusted by default", ip)
		}
	}
}

func TestClientIP(t *testing.T) {
	trusted := DefaultTrustedProxies()

	cases := []struct {
		name    string
		remote  string
		xff     []string
		noTrust bool
		want    string
	}{
		{name: "no proxy", remote: "198.51.100.7:4321", want: "198.51.100.7"},
		{
			// Hostile: a direct client cannot pick its own key.
			name:   "untrusted remote ignores spoofed XFF",
			remote: "198.51.100.7:4321", xff: []string{"203.0.113.9"},
			want: "198.51.100.7",
		},
		{
			name:   "trusted proxy, one client",
			remote: "127.0.0.1:5000", xff: []string{"203.0.113.9"},
			want: "203.0.113.9",
		},
		{
			// Hostile: the client sent its own XFF entry; the proxy appended
			// the real address. The rightmost untrusted entry wins.
			name:   "spoofed entry left of real client",
			remote: "127.0.0.1:5000", xff: []string{"6.6.6.6, 203.0.113.9"},
			want: "203.0.113.9",
		},
		{
			name:   "caddy and web proxy chain",
			remote: "172.18.0.3:40000", xff: []string{"203.0.113.9, 172.18.0.1"},
			want: "203.0.113.9",
		},
		{
			name:   "multiple XFF headers are one list",
			remote: "10.0.0.2:1", xff: []string{"6.6.6.6", "203.0.113.9, 10.0.0.5"},
			want: "203.0.113.9",
		},
		{
			// Hostile: garbage left of a valid client is never reached.
			name:   "garbage left of client",
			remote: "127.0.0.1:5000", xff: []string{"<script>, 203.0.113.9"},
			want: "203.0.113.9",
		},
		{
			// Hostile: garbage where the client should be. Stop and use the
			// last trusted hop to its right, never anything further left.
			name:   "garbage stops the walk",
			remote: "127.0.0.1:5000", xff: []string{"6.6.6.6, not-an-ip, 10.0.0.9"},
			want: "10.0.0.9",
		},
		{
			name:   "garbage right next to remote",
			remote: "127.0.0.1:5000", xff: []string{"6.6.6.6, unknown"},
			want: "127.0.0.1",
		},
		{
			name:   "empty entry stops the walk",
			remote: "127.0.0.1:5000", xff: []string{"6.6.6.6,,"},
			want: "127.0.0.1",
		},
		{
			name:   "IPv4-mapped client is unmapped",
			remote: "[::ffff:127.0.0.1]:5000", xff: []string{"::ffff:203.0.113.9"},
			want: "203.0.113.9",
		},
		{
			name:   "IPv4-mapped untrusted remote is unmapped",
			remote: "[::ffff:198.51.100.7]:5000", xff: []string{"203.0.113.9"},
			want: "198.51.100.7",
		},
		{
			name:   "IPv6 client",
			remote: "[::1]:5000", xff: []string{"2001:db8::1"},
			want: "2001:db8::1",
		},
		{
			name:   "all-trusted chain uses leftmost",
			remote: "127.0.0.1:5000", xff: []string{"192.168.1.20, 10.0.0.4"},
			want: "192.168.1.20",
		},
		{
			name:   "trusted remote, no XFF",
			remote: "127.0.0.1:5000",
			want:   "127.0.0.1",
		},
		{
			name:   "no trusted proxies ignores XFF",
			remote: "127.0.0.1:5000", xff: []string{"203.0.113.9"},
			noTrust: true, want: "127.0.0.1",
		},
		{
			name:   "entry with port",
			remote: "127.0.0.1:5000", xff: []string{"203.0.113.9:1234"},
			want: "203.0.113.9",
		},
		{
			name:   "remote without port",
			remote: "198.51.100.7", want: "198.51.100.7",
		},
		{
			name:   "unparseable remote kept as is",
			remote: "pipe", xff: []string{"203.0.113.9"},
			want: "pipe",
		},
		{name: "empty remote", remote: "", want: "unknown"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			// X-Real-IP and Forwarded are never read.
			r.Header.Set("X-Real-IP", "6.6.6.7")
			r.Header.Set("Forwarded", "for=6.6.6.8")
			tp := trusted
			if tc.noTrust {
				tp = TrustedProxies{}
			}
			if got := ClientIP(r, tp); got != tc.want {
				t.Fatalf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClientIPLongHeader(t *testing.T) {
	// Hostile: a huge chain of trusted entries still resolves without error.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "203.0.113.9, "+strings.Repeat("10.0.0.1, ", 5000)+"10.0.0.1")
	if got := ClientIP(r, DefaultTrustedProxies()); got != "203.0.113.9" {
		t.Fatalf("ClientIP = %q", got)
	}
}
