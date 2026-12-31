package mdtext

import "testing"

func TestFoldLabel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"  More   details\n\there  ", "More details here"},
		{"<script>alert(1)</script>", "&lt;script&gt;alert(1)&lt;/script&gt;"},
		{"R&D &amp; &#65; & a", "R&amp;D &amp;amp; &amp;#65; & a"},
		{"</summary><img src=x>", "&lt;/summary&gt;&lt;img src=x&gt;"},
	}
	for _, tc := range cases {
		if got := FoldLabel(tc.in); got != tc.want {
			t.Errorf("FoldLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
