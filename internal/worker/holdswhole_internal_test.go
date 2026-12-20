package worker

import "testing"

func TestHoldsWhole(t *testing.T) {
	for _, c := range []struct {
		out, want string
		ok        bool
	}{
		{"ok 0.6.1\n", "ok 0.6.1", true},
		{"ok 0.6.10\n", "ok 0.6.1", false},
		{"ok 0.6.1.0", "ok 0.6.1", false},
		{"ok 10.6.1", "0.6.1", false},
		{"v1.0.6.1", "0.6.1", false},
		{"ok 0.6.10 then ok 0.6.1.", "ok 0.6.1", true},
		{"deployed 0.6.1, done", "deployed 0.6.1", true},
		{"anything", "", false},
	} {
		if c.want == "" {
			continue
		}
		if got := holdsWhole(c.out, c.want); got != c.ok {
			t.Errorf("holdsWhole(%q, %q) = %v", c.out, c.want, got)
		}
	}
}
