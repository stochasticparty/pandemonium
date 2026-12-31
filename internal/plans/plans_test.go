package plans

import (
	"strings"
	"testing"

	"github.com/stochasticparty/pandemonium/internal/space"
	"github.com/stochasticparty/pandemonium/internal/version"
)

func TestOverlapFollowsBoundaries(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"src/checkout", "./src/checkout/timer.js", true}, {"src/checkout/**", "src/checkout/timer.js", true},
		{"retryAfter", "Retry.retryAfter", true}, {"**", "src/checkout/timer.js", true}, {`src\checkout`, "src/checkout/a.js", true},
		{"src/check", "src/checkout/timer.js", false}, {"Retry.retryAfter", "Retry.limit", false},
	} {
		if got := len(overlap([]string{c.a}, []string{c.b})) == 1; got != c.want {
			t.Errorf("%s and %s overlap: %v", c.a, c.b, got)
		}
	}
}

func TestAFutureFormatWithoutAVersionStillWarns(t *testing.T) {
	warning := outdated([]*space.Tuple{
		{V: space.Format, App: version.Current, By: space.Actor{Owner: "jules", Name: "Jules Chen"}},
		{V: space.Format + 1, By: space.Actor{Owner: "ana", Name: "Ana Torres"}},
	})
	if !strings.HasPrefix(warning, "Ana Torres uses Pandemonium a newer version and") {
		t.Error(warning)
	}
}
