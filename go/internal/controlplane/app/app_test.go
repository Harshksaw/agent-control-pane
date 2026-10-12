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
