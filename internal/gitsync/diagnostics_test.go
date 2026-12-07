package gitsync

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestDiagnosticRedaction(t *testing.T) {
	c := Credentials{Username: "demo", Token: "fixture-only-secret"}
	encoded := base64.StdEncoding.EncodeToString([]byte(c.Username + ":" + c.Token))
	raw := "fatal: failed at https://name:other-secret@github.com/demo/repo.git?key=hidden-query\nAuthorization: Basic " + encoded + "\nremote: " + c.Token + " github_pat_fakevalue\n"
	detail := c.diagnosticText(raw)
	for _, value := range []string{c.Token, encoded, "other-secret", "hidden-query", "github_pat_fakevalue"} {
		if strings.Contains(detail, value) {
			t.Fatal("credential leaked", detail)
		}
	}
	if !strings.Contains(detail, "fatal: failed at https://github.com/demo/repo.git") {
		t.Fatal(detail)
	}
}
