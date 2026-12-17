package compiler

import "testing"

func TestSemRange(t *testing.T) {
	cases := []struct {
		rng string
		yes []string
		no  []string
	}{
		{">=18 <20", []string{"v18.0.0", "v19.9.9"}, []string{"v17.9.9", "v20.0.0", "v20.0.0-rc.1"}},
		{"^1.2.3", []string{"v1.2.3", "v1.9.0"}, []string{"v1.2.2", "v2.0.0"}},
		{"^0.2.3", []string{"v0.2.3", "v0.2.9"}, []string{"v0.3.0", "v0.2.2"}},
		{"^0.0.3", []string{"v0.0.3"}, []string{"v0.0.4"}},
		{"^1.x", []string{"v1.0.0", "v1.5.0"}, []string{"v2.0.0"}},
		{"~1.2", []string{"v1.2.0", "v1.2.9"}, []string{"v1.3.0"}},
		{"~1.2.3", []string{"v1.2.3", "v1.2.9"}, []string{"v1.2.2", "v1.3.0"}},
		{"~1", []string{"v1.9.0"}, []string{"v2.0.0"}},
		{"1.x", []string{"v1.0.0", "v1.9.9"}, []string{"v2.0.0", "v0.9.0"}},
		{"1.2.x", []string{"v1.2.7"}, []string{"v1.3.0"}},
		{"*", []string{"v0.0.1", "v9.9.9"}, []string{"v1.0.0-rc.1"}},
		{"", []string{"v1.0.0"}, nil},
		{"1.2.3", []string{"v1.2.3"}, []string{"v1.2.4"}},
		{"v1.2.3", []string{"v1.2.3"}, []string{"v1.2.4"}},
		{"=1.2.3", []string{"v1.2.3"}, []string{"v1.2.4"}},
		{"1.2 - 1.4", []string{"v1.2.0", "v1.4.9"}, []string{"v1.1.9", "v1.5.0"}},
		{"1.2.3 - 2.3.4", []string{"v2.3.4"}, []string{"v2.3.5"}},
		{"<2 || >=3", []string{"v1.0.0", "v3.1.0"}, []string{"v2.5.0"}},
		{">= 1.2.3", []string{"v1.2.3"}, []string{"v1.2.2"}},
		{">1.2", []string{"v1.3.0"}, []string{"v1.2.9"}},
		{"<=1.2", []string{"v1.2.9"}, []string{"v1.3.0"}},
		{">1.2.3", []string{"v1.2.4"}, []string{"v1.2.3"}},
		{"^1.2.3-beta.2", []string{"v1.2.3-beta.2", "v1.2.3-beta.3", "v1.2.3", "v1.5.0"}, []string{"v1.2.3-beta.1", "v1.3.0-beta.1"}},
		{">=1.0.0 <1.0.2 || ^2", []string{"v1.0.1", "v2.4.0"}, []string{"v1.0.2", "v3.0.0"}},
		{"1.2.3", nil, []string{"0123abc"}}, // a commit hash never satisfies
	}
	for _, c := range cases {
		r, err := ParseSemRange(c.rng)
		if err != nil {
			t.Fatalf("%q: %v", c.rng, err)
		}
		for _, v := range c.yes {
			if !r.Satisfies(v) {
				t.Errorf("%q should accept %s", c.rng, v)
			}
		}
		for _, v := range c.no {
			if r.Satisfies(v) {
				t.Errorf("%q should reject %s", c.rng, v)
			}
		}
	}
	for _, bad := range []string{"abc", "1.2.3.4", ">=", "1.x.3-rc", "^", "1 -"} {
		if _, err := ParseSemRange(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
}
