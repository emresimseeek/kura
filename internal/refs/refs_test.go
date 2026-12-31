package refs

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	keys := func(k ...string) Refs { return Refs{IssueKeys: k} }
	tests := []struct {
		name, md string
		want     Refs
	}{
		{"empty", "", Refs{}},
		{"keys in order, unique", "Fix NOVA-12, AB2-3 and NOVA-12. (ZZ-1)", keys("NOVA-12", "AB2-3", "ZZ-1")},
		{"key punctuation", "NOVA-1- **NOVA-2** NOVA-3/ _ok_ [NOVA-4]", keys("NOVA-1", "NOVA-2", "NOVA-3", "NOVA-4")},
		{"not keys", "A-1 ABCDEFGHIJK-1 nova-1 xNOVA-1 NOVA-1x NOVA-01 NOVA-0 1AB-2 NOVA-1-rc a/NOVA-1 şNOVA-1 NOVA-1ş X-NOVA-1", Refs{}},
		{"urls", "see https://e.org/NOVA-1?q=NOVA-2 www.e.org/NOVA-3 <http://x/NOVA-4>", Refs{}},
		{"link target", "[NOVA-5](https://e.org/NOVA-6) [x](/i/NOVA-7 \"t\")\n\n[r]: /i/NOVA-8", keys("NOVA-5")},
		{"users and pages", "[@Ann Lee](/u/u-1) [Home](/p/p_1) [@Bo](/u/2) [@Ann](/u/u-1) [a [b] c](/p/3)",
			Refs{UserIDs: []string{"u-1", "2"}, PageIDs: []string{"p_1", "3"}}},
		{"parts of pages", "[a](/p/1#the-heading) [b](/p/2#değişiklikler) [c](/p/3#) [d](/p/1)", Refs{PageIDs: []string{"1", "2", "3"}}},
		{"not mentions", "[Ann](/u/1) ![img](/p/2) [x](/p/) [x](https://e.org/p/3)", Refs{}},
		{"backtick fence", "```go\nNOVA-1 [@A](/u/1)\n```\nNOVA-2", keys("NOVA-2")},
		{"tilde fence", "~~~\nNOVA-1\n```\nNOVA-3\n~~~\nNOVA-2", keys("NOVA-2")},
		{"longer fence", "````\n```\nNOVA-1\n````\nNOVA-2", keys("NOVA-2")},
		{"unclosed backticks", "NOVA-2\n```\nNOVA-1\n\nNOVA-3", keys("NOVA-2")},
		{"unclosed tildes", "~~~\n[P](/p/1)", Refs{}},
		{"quoted and listed fence", "> ```\n> NOVA-1\n> ```\n- ```\n  NOVA-3\n  ```\nNOVA-2", keys("NOVA-2")},
		{"fence without an end in a list", "- ```\n  NOVA-1\n\n  NOVA-3\nNOVA-2", keys("NOVA-2")},
		{"inline code", "`NOVA-1` ``a ` NOVA-3`` ```NOVA-4``` `[@A](/u/1)` NOVA-2", keys("NOVA-2")},
		{"multiline span", "`a\nNOVA-1` NOVA-2", keys("NOVA-2")},
		{"unmatched backtick", "a ` NOVA-1\n\nNOVA-2 ` \\` NOVA-3 `", keys("NOVA-1", "NOVA-2", "NOVA-3")},
		{"span does not cross items", "- a ` b\n- NOVA-1 `", keys("NOVA-1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Parse(tt.md); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse(%q) = %+v, want %+v", tt.md, got, tt.want)
			}
		})
	}
}

func TestOutsideCode(t *testing.T) {
	const md = "a `b` c\n\n```\nd\n```\n\n    e\n\n- f ``g`h``\n  \\`i\\`\n~~~\nj"
	if got, want := OutsideCode(md, strings.ToUpper), "A `b` C\n\n```\nd\n```\n\n    e\n\n- F ``g`h``\n  \\`I\\`\n~~~\nj"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := OutsideCode(md, func(text string) string { return text }); got != md {
		t.Errorf("an unchanged text became %q", got)
	}
}

// The sign that stands for a code span cannot be written by hand: it would repeat the code.
func TestOutsideCodeKeepsASignInTheTextApart(t *testing.T) {
	got := OutsideCode("`code` \x000\x00", func(text string) string { return text })
	if want := "`code` \uFFFD0\uFFFD"; got != want {
		t.Errorf("OutsideCode = %q, want %q", got, want)
	}
}
