package gitsync

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubURL(t *testing.T) {
	for _, raw := range []string{"file:///tmp/repo", "https://evil.example/a/b", "https://github.com.evil/a/b", "https://name:secret@github.com/a/b", "https://github.com/a/b?token=secret", "https://github.com/a/b#x", "https://github.com/a/b/c", "https://github.com:443/a/b", "https://github.com/a/../b"} {
		if _, err := GitHubURL(raw); err == nil {
			t.Errorf("accepted unsafe URL %q", raw)
		}
	}
	if u, err := GitHubURL("https://github.com/fixture/notes.git"); err != nil || u != "https://github.com/fixture/notes.git" {
		t.Fatal("valid repo rejected")
	}
}

func TestGitHubCredentialScope(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_ASKPASS", "")
	t.Setenv("SSH_ASKPASS", "")
	// A server's credential store must neither override nor receive the web token.
	store := filepath.Join(root, ".git-credentials")
	const existing = "https://server:server-only@github.com\n"
	if err := os.WriteFile(store, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".gitconfig")
	if err := os.WriteFile(config, []byte("[credential]\n\thelper = store\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	c := Credentials{Token: `fixture-$HOME-'"-token`}
	const repo = "https://github.com/fixture/notes.git"
	for _, remote := range []string{repo, "http://github.com/a/b", "https://github.com.example/a/b", "https://github.com:8443/a/b"} {
		cmd := c.command(t.Context(), nil, "credential", "fill")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader("url=" + remote + "\n\n")
		args := strings.Join(cmd.Args, "\n")
		if strings.Contains(args, c.Token) || strings.Contains(args, base64.StdEncoding.EncodeToString([]byte("x-access-token:"+c.Token))) {
			t.Fatal("credential visible in process arguments")
		}
		out, err := cmd.Output()
		if remote == repo {
			if err != nil || !strings.Contains(string(out), "username=x-access-token\npassword="+c.Token+"\n") {
				t.Fatalf("GitHub credential challenge: %v", err)
			}
		} else if err == nil || len(out) != 0 {
			t.Fatalf("received credentials outside GitHub HTTPS: %s", remote)
		}
	}
	cmd := c.command(t.Context(), nil, "credential", "approve")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader("url=" + repo + "\nusername=x-access-token\npassword=" + c.Token + "\n\n")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(store); err != nil || string(data) != existing {
		t.Fatal("server credential store was changed")
	}
}

func TestGitCredentialValidation(t *testing.T) {
	for _, c := range []Credentials{
		{Username: "fixture\npassword=other"}, {Username: "fixture:other"},
		{Token: "fixture\rtest"}, {Token: "fixture\x00test"},
	} {
		if c.Validate() == nil {
			t.Error("accepted malformed Git credentials")
		}
	}
}
