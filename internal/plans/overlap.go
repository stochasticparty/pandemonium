package plans

import (
	"regexp"
	"slices"
	"strings"
)

var separators = regexp.MustCompile(`[/.#:\\]+`)

// Compare paths or dotted interfaces by whole segments. Agents name things loosely, so retryAfter matches
// Retry.retryAfter. Goals are left for the agent to judge.
func segments(value string) []string {
	value, _, _ = strings.Cut(strings.ToLower(value), "*")
	return filter(separators.Split(value, -1), func(s string) bool { return s != "" })
}

func contains(long, short []string) bool {
	for i := 0; i+len(short) <= len(long); i++ {
		if slices.Equal(long[i:i+len(short)], short) {
			return true
		}
	}
	return false
}

func overlap(mine, theirs []string) []string {
	return filter(theirs, func(b string) bool {
		y := segments(b)
		return slices.ContainsFunc(mine, func(a string) bool {
			x := segments(a)
			return contains(x, y) || contains(y, x)
		})
	})
}
