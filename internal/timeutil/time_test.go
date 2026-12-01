package timeutil

import (
	"testing"
	"time"
)

func TestParseISO(t *testing.T) {
	cases := []struct {
		input string
		want  bool
		year  int
	}{
		{"", false, 0},
		{"not-a-timestamp", false, 0},
		{"2026-10-16T12:00:00Z", true, 2026},
		{"2026-10-16T12:00:00.123456Z", true, 2026},
		{"2026-10-16T12:00:00+02:00", true, 2026},
		{"2026-10-16T12:00:00.999999", true, 2026},
		{"2026-10-16T12:00:00", true, 2026},
	}

	for _, tc := range cases {
		parsed, ok := ParseISO(tc.input)
		if ok != tc.want {
			t.Errorf("ParseISO(%q) ok=%v, want %v", tc.input, ok, tc.want)
			continue
		}
		if ok {
			if parsed.Location() != time.UTC {
				t.Errorf("ParseISO(%q) location=%v, want UTC", tc.input, parsed.Location())
			}
			if parsed.Year() != tc.year {
				t.Errorf("ParseISO(%q) year=%d, want %d", tc.input, parsed.Year(), tc.year)
			}
		}
	}
}
