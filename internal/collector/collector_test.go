package collector

import "testing"

func TestAddress(t *testing.T) {
	if got := Address("", false, URL); got != URL {
		t.Errorf("not set: %q, want the built-in address", got)
	}
	for setting, want := range map[string]string{"": "", " off ": "", "false": "", " https://x.example/f ": "https://x.example/f"} {
		if got := Address(setting, true, URL); got != want {
			t.Errorf("set to %q: %q, want %q", setting, got, want)
		}
	}
}
