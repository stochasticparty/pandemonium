package workspace

import "testing"

func TestSlugs(t *testing.T) {
	for name, want := range map[string]string{"Inés  de la Roca": "ines-de-la-roca", "O'Brien_Jr": "obrien-jr", "李": ""} {
		if got := slug(name); got != want {
			t.Errorf("slug(%q) = %q, not %q", name, got, want)
		}
	}
}
