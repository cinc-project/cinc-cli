package resolver

import (
	"slices"
	"testing"
)

// TestCanonicalizeFormatsFloatsLikeChef checks the revision_id's attribute
// form: chef renders a Float with Kernel.format("%.15g"), so 3.0 hashes as
// "3", not the "3.0" Ruby's JSON wrote. Integers keep their text.
func TestCanonicalizeFormatsFloatsLikeChef(t *testing.T) {
	raw := []byte(`{"b":3.0,"a":[0.1,1.0e+20,1.0e-05,0.30000000000000004,-2.5,100.0],"c":3,"d":123456789012345678901234567890}`)
	v, err := parseOrdered(raw)
	if err != nil {
		t.Fatal(err)
	}
	got := canonicalize(v)
	want := `{"a":[0.1,1e+20,1e-05,0.3,-2.5,100],"b":3,"c":3,"d":123456789012345678901234567890}`
	if got != want {
		t.Errorf("canonicalize = %s\nwant          %s", got, want)
	}
}

// TestDedupeRunListMatchesChefRunList checks the run list against
// Chef::RunList#<<, which drops an item equal (type, name, version) to one
// already present.
func TestDedupeRunListMatchesChefRunList(t *testing.T) {
	cases := []struct {
		in, want []string
	}{
		{
			in:   []string{"app", "recipe[app]", "app::default", "recipe[app::extra]", "app"},
			want: []string{"app", "app::default", "recipe[app::extra]"},
		},
		{
			// A role and a recipe of the same name are different items.
			in:   []string{"role[web]", "recipe[web]", "web"},
			want: []string{"role[web]", "recipe[web]"},
		},
		{
			// The version is part of the item.
			in:   []string{"app@1.0.0", "recipe[app@1.0.0]", "app", "recipe[app@2.0]"},
			want: []string{"app@1.0.0", "app", "recipe[app@2.0]"},
		},
	}
	for _, tc := range cases {
		if got := dedupeRunList(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("dedupeRunList(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
