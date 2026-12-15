package cli

import (
	"strings"
	"testing"
	"time"
)

func TestParseSince(t *testing.T) {
	ok := map[string]time.Duration{"48h": 48 * time.Hour, "90m": 90 * time.Minute, "7d": 7 * 24 * time.Hour, "1d": 24 * time.Hour}
	for in, want := range ok {
		got, err := parseSince(in)
		if err != nil || got != want {
			t.Errorf("parseSince(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "7", "d", "0d", "-2d", "1.5d", "2w", "0h", "-1h", "soon", "99999999999d", "106752d"} {
		if _, err := parseSince(in); err == nil || !strings.Contains(err.Error(), "--since") {
			t.Errorf("parseSince(%q): want a --since error, got %v", in, err)
		}
	}
}
