package watcher

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/terminal"
)

type LogMatch struct {
	Pattern   string
	Line      string
	ResetHint string
	FilePath  string
}

var (
	daysRegex  = regexp.MustCompile(`(\d+)\s*d(?:ay)?`)
	hoursRegex = regexp.MustCompile(`(\d+)\s*h(?:our)?`)
	minsRegex  = regexp.MustCompile(`(\d+)\s*m(?:in)?(?:ute)?`)
)

// MatchQuotaLine inspects a single line (stripping ANSI escape sequences) for known quota wall signatures.
func MatchQuotaLine(line string) (LogMatch, bool) {
	clean := terminal.StripANSI(line)

	var pattern string
	if config.IndividualQuotaRegex.MatchString(clean) {
		pattern = "INDIVIDUAL_QUOTA"
	} else if config.ResourceExhaustedRegex.MatchString(clean) {
		pattern = "RESOURCE_EXHAUSTED"
	} else if config.WeeklyQuotaRegex.MatchString(clean) {
		pattern = "WEEKLY_QUOTA"
	}
	if pattern == "" {
		return LogMatch{}, false
	}

	var hint string
	if sub := config.ResetHintRegex.FindStringSubmatch(clean); len(sub) > 1 {
		hint = sub[1]
	}
	return LogMatch{
		Pattern:   pattern,
		Line:      clean,
		ResetHint: hint,
	}, true
}

func ParseResetMinutes(hint string) int {
	if hint == "" {
		return config.DefaultCooldownMinutes
	}

	cleanHint := strings.TrimSpace(strings.ToLower(hint))
	cleanHint = strings.TrimPrefix(cleanHint, "~")
	cleanHint = strings.TrimSpace(cleanHint)

	days := 0
	if m := daysRegex.FindStringSubmatch(cleanHint); len(m) > 1 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			days = v
		}
	}

	hours := 0
	if m := hoursRegex.FindStringSubmatch(cleanHint); len(m) > 1 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			hours = v
		}
	}

	mins := 0
	if m := minsRegex.FindStringSubmatch(cleanHint); len(m) > 1 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			mins = v
		}
	}

	total := (days * 24 * 60) + (hours * 60) + mins
	if total <= 0 {
		return config.DefaultCooldownMinutes
	}
	return total
}
