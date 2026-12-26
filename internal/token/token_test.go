package token

import "testing"

func TestEstimate(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"abcd", 1},
		{"abcde", 2},
		{"abcdefgh", 2},
		{"中", 1},      // 0.75 -> ceil 1
		{"中文", 2},     // 1.5 -> ceil 2
		{"中文中文", 3},   // 3.0
		{"abcd中文", 2}, // 1 + 1.5 = 2.5 -> 3? see below
	}
	for _, c := range cases[:6] {
		if got := Estimate(c.in); got != c.want {
			t.Errorf("Estimate(%q) = %d, want %d", c.in, got, c.want)
		}
	}
	// abcd = 1.0 token, 中文 = 1.5 tokens -> 2.5 -> 3
	if got := Estimate("abcd中文"); got != 3 {
		t.Errorf("Estimate(abcd中文) = %d, want 3", got)
	}
	if got := EstimateBytes([]byte("abcd")); got != 1 {
		t.Errorf("EstimateBytes(abcd) = %d, want 1", got)
	}
	if got := EstimateBytes([]byte{0xff}); got != 1 {
		t.Errorf("invalid byte should count as one token, got %d", got)
	}
}
