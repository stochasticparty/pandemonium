package version

import "testing"

func TestVersionsCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.4.0", "0.3.0", true}, {"0.10.0", "0.9.0", true}, {"1.0.0", "0.9.9", true},
		{"0.3.1", "0.3.0", false}, {"0.3.0", "0.4.0", false}, {"", "0.3.0", false}, {"next", "0.3.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
