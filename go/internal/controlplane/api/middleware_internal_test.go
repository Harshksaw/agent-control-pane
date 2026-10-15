package api

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	for _, tc := range []struct {
		name, remote string
		xff          []string
		want         string
	}{
		{"direct client", "203.0.113.7:5555", nil, "203.0.113.7"},
		{"direct client claims another address", "203.0.113.7:5555", []string{"198.51.100.1"}, "203.0.113.7"},
		{"behind the dashboard", "127.0.0.1:5555", []string{"203.0.113.7"}, "203.0.113.7"},
		{"forged entry on the left is ignored", "127.0.0.1:5555", []string{"198.51.100.1, 203.0.113.7"}, "203.0.113.7"},
		{"a second local proxy appends loopback", "127.0.0.1:5555", []string{"203.0.113.7, 127.0.0.1"}, "203.0.113.7"},
		{"split across headers", "[::1]:5555", []string{"198.51.100.1", "2001:db8::9"}, "2001:db8::9"},
		{"loopback with nothing forwarded", "127.0.0.1:5555", nil, "127.0.0.1"},
		{"garbage forwarded", "127.0.0.1:5555", []string{"not-an-ip"}, "127.0.0.1"},
	} {
		r := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
		r.RemoteAddr = tc.remote
		for _, v := range tc.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := clientIP(r); got != tc.want {
			t.Errorf("%s: clientIP = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestOriginAllowed(t *testing.T) {
	patterns := []string{"dash.example.com:3000", "*.tail1234.ts.net:3000"}
	for origin, want := range map[string]bool{
		"http://cp.local:8080":              true, // same host as the request
		"http://DASH.example.com:3000":      true,
		"https://box.tail1234.ts.net:3000":  true,
		"https://box.tail1234.ts.net:3001":  false,
		"https://evil.example":              false,
		"null":                              false,
		"":                                  false,
		"http://dash.example.com:3000.evil": false,
	} {
		if got := originAllowed(origin, "cp.local:8080", patterns); got != want {
			t.Errorf("originAllowed(%q) = %v, want %v", origin, got, want)
		}
	}
}
