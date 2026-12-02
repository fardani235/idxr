package index

import "testing"

func TestHitLocator(t *testing.T) {
	cases := []struct {
		name string
		hit  Hit
		want string
	}{
		{"one line", Hit{FirstLine: 14, LastLine: 14}, "line 14"},
		{"line range", Hit{FirstLine: 14, LastLine: 38}, "lines 14-38"},
		{"page", Hit{Page: 12}, "page 12"},
		{"page wins over lines", Hit{Page: 3, FirstLine: 1, LastLine: 9}, "page 3"},
	}
	for _, c := range cases {
		if got := c.hit.Locator(); got != c.want {
			t.Errorf("%s: Locator() = %q, want %q", c.name, got, c.want)
		}
	}
}
