package paths

import "testing"

func TestBelowRoot(t *testing.T) {
	cases := []struct {
		root, canonical, want string
		holds                 bool
	}{
		{"/var/log", "/var/log", "", true},
		{"/var/log", "/var/log/a", "a", true},
		{"/var/log", "/var/logdata", "", false},
		{"/var/log", "/var", "", false},
		{"/", "/", "", true},
		{"/", "/etc", "etc", true},
		{"/", "/var/log/a.log", "var/log/a.log", true},
	}
	for _, c := range cases {
		got, holds := belowRoot(c.root, c.canonical)
		if got != c.want || holds != c.holds {
			t.Errorf("belowRoot(%q, %q) = %q, %v; want %q, %v", c.root, c.canonical, got, holds, c.want, c.holds)
		}
	}
}

func TestRootOfSlash_HoldsEveryPath(t *testing.T) {
	if rel, ok := relativeToRoot("/", "/"); !ok || rel != "." {
		t.Errorf("relativeToRoot(/, /) = %q, %v; want ., true", rel, ok)
	}
	if rel, ok := relativeToRoot("/", "/var/log"); !ok || rel != "var/log" {
		t.Errorf("relativeToRoot(/, /var/log) = %q, %v; want var/log, true", rel, ok)
	}
	if root, ok := nearestRoot("/srv/a", []string{"/"}); !ok || root != "/" {
		t.Errorf("nearestRoot(/srv/a, [/]) = %q, %v; want /, true", root, ok)
	}
}

func TestRootOfSlash_HiddenRuleReadsEveryComponentWhole(t *testing.T) {
	cases := []struct{ root, canonical, want string }{
		{"/", "/.env/a.log", ".env"},
		{"/", "/srv/.git/x", ".git"},
		{"/", "/srv/a.log", ""},
		{"/", "/", ""},
		{"/srv", "/srv/.a", ".a"},
	}
	for _, c := range cases {
		if got := hiddenComponentBelow(c.root, c.canonical); got != c.want {
			t.Errorf("hiddenComponentBelow(%q, %q) = %q, want %q", c.root, c.canonical, got, c.want)
		}
	}
}
