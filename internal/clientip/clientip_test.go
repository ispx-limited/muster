package clientip

import "testing"

func TestClientIP(t *testing.T) {
	r := New([]string{"10.0.0.0/8", "not a cidr"})
	cases := []struct {
		name, remote, xff, want string
	}{
		{"no header", "192.0.2.1:5000", "", "192.0.2.1"},
		{"bare host", "192.0.2.1", "", "192.0.2.1"},
		{"header from an untrusted peer is ignored", "192.0.2.1:5000", "198.51.100.7", "192.0.2.1"},
		{"trusted proxy", "10.1.1.1:5000", "198.51.100.7", "198.51.100.7"},
		{"a client-written entry left of the real one is ignored", "10.1.1.1:5000", "203.0.113.9, 198.51.100.7", "198.51.100.7"},
		{"chain of trusted proxies", "10.1.1.1:5000", "198.51.100.7, 10.2.2.2", "198.51.100.7"},
		{"all trusted", "10.1.1.1:5000", "10.2.2.2", "10.1.1.1"},
		{"garbage entries skipped", "10.1.1.1:5000", "198.51.100.7, nonsense", "198.51.100.7"},
	}
	for _, tc := range cases {
		if got := r.ClientIP(tc.remote, tc.xff); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := New(nil).ClientIP("192.0.2.1:1", "198.51.100.7"); got != "192.0.2.1" {
		t.Errorf("no trusted proxies: got %q", got)
	}
}
