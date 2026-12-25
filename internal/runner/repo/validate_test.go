package repo

import "testing"

func TestValidateJobBranchAny(t *testing.T) {
	t.Parallel()
	ok := []struct {
		branch, key string
		former      []string
	}{
		{"kura/kur-1", "KUR-1", nil},
		{"kura/kur-1-2", "KUR-1", nil},
		{"kura/kur-1-12", "KUR-1", nil},
		{"kura/old-12", "NEW-12", []string{"OLD"}},
		{"kura/old-12-3", "NEW-12", []string{"OLD"}},
	}
	for _, tc := range ok {
		if err := ValidateJobBranchAny(tc.branch, tc.key, "main", tc.former); err != nil {
			t.Errorf("ValidateJobBranchAny(%q, %q, %v) unexpected error: %v", tc.branch, tc.key, tc.former, err)
		}
	}
	bad := []struct {
		branch, key string
		former      []string
	}{
		{"kura/kur-1-0", "KUR-1", nil},
		{"kura/kur-1-1", "KUR-1", nil},
		{"kura/kur-1-02", "KUR-1", nil},
		{"kura/kur-1-foo", "KUR-1", nil},
		{"kura/kur-2", "KUR-1", nil},
		{"kura/other-12", "NEW-12", []string{"OLD"}},
		{"kura/old-99", "NEW-12", []string{"OLD"}},
	}
	for _, tc := range bad {
		if err := ValidateJobBranchAny(tc.branch, tc.key, "main", tc.former); err == nil {
			t.Errorf("ValidateJobBranchAny(%q, %q, %v) succeeded, want error", tc.branch, tc.key, tc.former)
		}
	}
}
