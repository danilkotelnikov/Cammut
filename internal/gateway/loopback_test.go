package gateway

import "testing"

// An address that does not parse as an IP must stay tracked by the failed-token throttle; only a real loopback peer is
// exempt. Before this test the parse failure returned true, so an unknown address skipped the throttle entirely.
func TestIsLoopbackTreatsUnparseableAsTracked(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"::ffff:127.0.0.1", true},
		{"", false},
		{"not-an-ip", false},
		{"203.0.113.7", false},
	}
	for _, c := range cases {
		if got := isLoopback(c.in); got != c.want {
			t.Errorf("isLoopback(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}
