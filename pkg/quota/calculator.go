package quota

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/alirezaopmc/promux/internal/timeutil"
)

func ParseResetTimestamp(isoStr string) (time.Time, bool) {
	return timeutil.ParseISO(isoStr)
}

func FormatResetDuration(target time.Time, now time.Time) string {
	diff := target.Sub(now)
	if diff <= 0 {
		return "now"
	}

	days := int(diff.Hours()) / 24
	hours := int(diff.Hours()) % 24
	mins := int(diff.Minutes()) % 60

	if days > 0 {
		if hours > 0 {
			return fmt.Sprintf("%dd %dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}

	if hours > 0 {
		if mins > 0 {
			return fmt.Sprintf("%dh %dm", hours, mins)
		}
		return fmt.Sprintf("%dh", hours)
	}

	if mins > 0 {
		return fmt.Sprintf("%dm", mins)
	}

	return "<1m"
}

// FormatCompactResetDuration returns a space-free countdown string for compact tables.
func FormatCompactResetDuration(target time.Time, now time.Time) string {
	return strings.ReplaceAll(FormatResetDuration(target, now), " ", "")
}

func clampPercentage(fraction float64) float64 {
	return math.Max(0.0, math.Min(100.0, fraction*100.0))
}

func FormatPercentage(fraction float64) string {
	return fmt.Sprintf("%.1f%%", clampPercentage(fraction))
}

// FormatWholePercentage formats a remaining fraction as a rounded whole-number percentage.
func FormatWholePercentage(fraction float64) string {
	return fmt.Sprintf("%.0f%%", clampPercentage(fraction))
}
