// Package version says which release this is and compares it with others.
package version

import (
	"strconv"
	"strings"
)

// Current is what this build writes on its records. A release tag has to match it.
// Raise the minor version whenever an older build would read new records differently.
const Current = "0.3.0"

// Newer compares major and minor only. Patch releases read every record the same way.
func Newer(a, b string) bool {
	parse := func(v string) (parts [2]int, ok bool) {
		fields := strings.SplitN(v, ".", 3)
		if len(fields) < 3 {
			return parts, false
		}
		for i := range parts {
			n, err := strconv.Atoi(fields[i])
			if err != nil {
				return parts, false
			}
			parts[i] = n
		}
		return parts, true
	}
	x, okX := parse(a)
	y, okY := parse(b)
	return okX && (!okY || x[0] > y[0] || x[0] == y[0] && x[1] > y[1])
}
