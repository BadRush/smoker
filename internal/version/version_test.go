package version

import "testing"

func TestResolveAgentVersion(t *testing.T) {
	t.Parallel()

	for _, legacy := range []string{"", " ", "1.0.0", "v1.0.0", "V1.0.0"} {
		if got := ResolveAgentVersion(legacy); got != Version {
			t.Fatalf("ResolveAgentVersion(%q) = %q, want %q", legacy, got, Version)
		}
	}

	if got := ResolveAgentVersion("v1.5.0-rc1"); got != "v1.5.0-rc1" {
		t.Fatalf("ResolveAgentVersion custom = %q, want v1.5.0-rc1", got)
	}
}
