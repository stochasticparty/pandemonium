package plans

import (
	"slices"

	"github.com/stochasticparty/pandemonium/internal/space"
)

func unique(values []string) []string {
	out := []string{}
	for _, v := range values {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func filter[T any](values []T, keep func(T) bool) []T {
	out := []T{}
	for _, v := range values {
		if keep(v) {
			out = append(out, v)
		}
	}
	return out
}

func ids(tuples []*space.Tuple) []string {
	out := []string{}
	for _, t := range tuples {
		out = append(out, t.ID)
	}
	return out
}

func last[T any](values []T) T { return values[len(values)-1] }
