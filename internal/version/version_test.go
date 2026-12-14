package version

import "testing"

func TestNewer(t *testing.T) {
	for _, tc := range []struct {
		remote, local string
		want          bool
	}{
		{"v2.0.0", "v1.9.9", true},
		{"v1.10.0", "v1.9.9", true},
		{"v1.2.4", "v1.2.3", true},
		{"v1.2.3", "v1.2.3", false},
		{"v1.2.3", "v1.2.4", false},
		{"v0.1.0", "dev", true},
		{"v1.0.0", "invalid", false},
	} {
		if got := Newer(tc.remote, tc.local); got != tc.want {
			t.Errorf("Newer(%q, %q) = %t, want %t", tc.remote, tc.local, got, tc.want)
		}
	}
	for _, tag := range []string{"", "dev", "1.2.3", "v1.2", "v1.x.3", "v1.2.3-rc1", "v1.02.3", "v1.2.3.4"} {
		if Newer(tag, "dev") {
			t.Errorf("invalid release %q offered as an update", tag)
		}
	}
}

func TestString(t *testing.T) {
	originalVersion, originalCommit := Version, Commit
	defer func() { Version, Commit = originalVersion, originalCommit }()
	Version = "v1.2.3"
	for commit, want := range map[string]string{"unknown": "v1.2.3", "abcdef1234567890": "v1.2.3 (abcdef1)"} {
		Commit = commit
		if got := String(); got != want {
			t.Errorf("String() = %q, want %q", got, want)
		}
	}
}
