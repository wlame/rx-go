package signatures

import "testing"

func TestGroupThousands_WritesACommaEveryThreeDigits(t *testing.T) {
	for _, c := range []struct {
		n    int
		want string
	}{{0, "0"}, {999, "999"}, {4097, "4,097"}, {20000, "20,000"}, {1234567, "1,234,567"}} {
		if got := groupThousands(c.n); got != c.want {
			t.Errorf("groupThousands(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}
