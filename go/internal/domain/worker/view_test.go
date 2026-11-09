package worker

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckView(t *testing.T) {
	for _, tc := range []struct {
		tab, panel string
		want       error
	}{
		{"", "", nil},
		{"ro-main", "terminal", nil},
		{"ro-home", "details", nil},
		{"ro-ab2c", "activity", nil},
		{"my_session.1", "sessions", nil},
		{strings.Repeat("a", 64), "", nil},
		{strings.Repeat("a", 65), "", ErrInvalidViewTab},
		{"ro main", "", ErrInvalidViewTab},
		{"ro-main;rm", "", ErrInvalidViewTab},
		{"ro-é", "", ErrInvalidViewTab},
		{"", "files", ErrInvalidViewPanel},
		{"", "Terminal", ErrInvalidViewPanel},
	} {
		if got := CheckView(tc.tab, tc.panel); !errors.Is(got, tc.want) {
			t.Errorf("CheckView(%q, %q) = %v, want %v", tc.tab, tc.panel, got, tc.want)
		}
	}
}
