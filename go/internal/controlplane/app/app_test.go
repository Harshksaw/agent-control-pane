package app

import (
	"slices"
	"testing"

	"github.com/Harshksaw/agent-control-pane/go/internal/platform/config"
)

func TestWebOrigins(t *testing.T) {
	base := map[string]string{"RO_DATABASE_URL": "postgres://x"}
	with := func(kv ...string) *config.Env {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return config.FromMap(m)
	}
	for _, tc := range []struct {
		name string
		env  *config.Env
		want []string
	}{
		{"development allows the local dashboard", with(), []string{"localhost:3000", "127.0.0.1:3000"}},
		{"development follows RO_WEB_PORT", with("RO_WEB_PORT", "3100"), []string{"localhost:3100", "127.0.0.1:3100"}},
		{"production allows nothing by default", with("RO_ENV", "production"), nil},
		{"an explicit list replaces the default", with("RO_WEB_ORIGINS", " 100.64.0.1:3000, ,box.tail1234.ts.net:3000 "),
			[]string{"100.64.0.1:3000", "box.tail1234.ts.net:3000"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := LoadConfig(tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(c.WebOrigins, tc.want) {
				t.Fatalf("WebOrigins = %q, want %q", c.WebOrigins, tc.want)
			}
		})
	}
}

// RO_DOWNLOAD_URL is pasted into a shell on a new machine, so only a plain
// https URL is accepted.
func TestDownloadURLMustBePlainHTTPS(t *testing.T) {
	for v, ok := range map[string]bool{
		"":                                      true,
		"https://cockpit.harshsaw.ca/downloads": true,
		"https://ro.example.com:8443/dl/":       true,
		"http://ro.example.com/downloads":       false,
		"https://ro.example.com/d;id":           false,
		"https://ro.example.com/$(id)":          false,
		"https://ro.example.com/a b":            false,
	} {
		_, err := LoadConfig(config.FromMap(map[string]string{
			"RO_DATABASE_URL": "postgres://x", "RO_DOWNLOAD_URL": v,
		}))
		if (err == nil) != ok {
			t.Errorf("RO_DOWNLOAD_URL=%q: err = %v, want ok=%v", v, err, ok)
		}
	}
}

func TestSignupSetting(t *testing.T) {
	for v, want := range map[string]bool{"": false, "closed": false, "open": true} {
		m := map[string]string{"RO_DATABASE_URL": "postgres://x"}
		if v != "" {
			m["RO_SIGNUP"] = v
		}
		c, err := LoadConfig(config.FromMap(m))
		if err != nil || c.OpenSignup != want {
			t.Errorf("RO_SIGNUP=%q: OpenSignup = %v, %v; want %v", v, c.OpenSignup, err, want)
		}
	}
	if _, err := LoadConfig(config.FromMap(map[string]string{"RO_DATABASE_URL": "postgres://x", "RO_SIGNUP": "yes"})); err == nil {
		t.Error("RO_SIGNUP=yes was accepted")
	}
}
