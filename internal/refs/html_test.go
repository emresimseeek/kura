package refs

import "testing"

// A list item with nothing but blanks is ordinary text, also for what looks for HTML.
func TestCommentsBesideEmptyListItems(t *testing.T) {
	for _, md := range []string{"- \n", "1. \r\n", "> - \n", "text\n\n-  \nmore"} {
		if got := WithoutComments(md + "<!-- hidden -->"); got != md {
			t.Errorf("WithoutComments(%q) = %q", md, got)
		}
	}
}
