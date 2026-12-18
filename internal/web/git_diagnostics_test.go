package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitDiagnosticsRetentionAndExport(t *testing.T) {
	a, _, data := publishFixture(t)
	for i := range 23 {
		saveGitLog(data, "测试", strings.Repeat("x", i+1))
	}
	if w := publicGet(a, "/admin/api/git/logs/export"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	h := testHandler(t, a)
	result := decodePageResponse[struct{ Logs []gitLogEntry }](t, editRequest(h, "GET", "/admin/api/git/logs", nil), 200)
	if len(result.Logs) != 20 || len(result.Logs[0].Detail) != 23 || len(result.Logs[19].Detail) != 4 {
		t.Fatalf("unexpected retention: %+v", result)
	}
	if w := editRequest(h, "GET", "/admin/api/git/logs/export", nil); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(w.Body.String(), strings.Repeat("x", 23)) {
		t.Fatal(w.Code, w.Header())
	}
	if info, err := os.Stat(filepath.Join(data, "git-diagnostics.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
}

func TestInstallCloneShowsOnlyCurrentSanitizedFailure(t *testing.T) {
	rt, dir := runtimeForTest(t)
	bin := t.TempDir()
	const token = "fixture-installer-secret"
	fake := "#!/bin/sh\nprintf '%s\\n' 'fatal: fixture repository unavailable' 'Authorization: Basic " + token + "' >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	saveGitLog(dir, "旧操作", "previous failure must stay private")
	w := runtimeRequest(rt, "POST", "/install/api/configure", nil, installInput{
		setupInput: setupInput{Mode: "clone", Repository: "https://github.com/example/vault.git", Token: token},
		Password:   testPassword, Confirmation: testPassword,
	})
	body := w.Body.String()
	if w.Code != 400 || !strings.Contains(body, `"gitLog"`) || !strings.Contains(body, "fixture repository unavailable") || strings.Contains(body, token) || strings.Contains(body, "previous failure") {
		t.Fatal(w.Code, body)
	}
	entries, err := readGitLogs(dir)
	if err != nil || len(entries) != 2 || !strings.Contains(entries[0].Detail, "fixture repository unavailable") || strings.Contains(entries[0].Detail, token) {
		t.Fatal(entries, err)
	}
}

func TestGitStatusRecordsRemoteFailure(t *testing.T) {
	a, _, remote, _ := gitApp(t)
	if err := os.Rename(remote, remote+"-offline"); err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, a)
	if w := editRequest(h, "GET", "/admin/api/git", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"offline"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	result := decodePageResponse[struct{ Logs []gitLogEntry }](t, editRequest(h, "GET", "/admin/api/git/logs", nil), 200)
	if len(result.Logs) != 1 || !strings.Contains(result.Logs[0].Detail, "git ls-remote") || !strings.Contains(result.Logs[0].Detail, "remote.git") {
		t.Fatalf("missing git stderr: %+v", result)
	}
}
