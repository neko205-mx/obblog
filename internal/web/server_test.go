package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"obblog/internal/vault"
)

func appForTest(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{"欢迎.md": "# Hello\n\n[[other]]", "other.md": "# Other", "photo.svg": `<svg xmlns="http://www.w3.org/2000/svg"/>`, ".hidden.md": "secret", "settings.json": "secret"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return configuredRuntime(t, dir, t.TempDir()).app, dir
}

func TestEndpoints(t *testing.T) {
	app, _ := appForTest(t)
	handler := testHandler(t, app)
	for _, tc := range []struct {
		method, path string
		code         int
		contains     string
	}{
		{"GET", "/admin/", 200, "OB Vault"},
		{"GET", "/admin/app.js", 200, "openNote"},
		{"GET", "/admin/style.css", 200, "@media"},
		{"GET", "/admin/graph.js", 200, "GraphView"},
		{"GET", "/admin/force.js", 200, "Mike Bostock"},
		{"GET", "/admin/graph-model.mjs", 200, "selectGraph"},
		{"GET", "/admin/editor.js", 200, "NoteEditor"},
		{"GET", "/admin/editor-model.mjs", 200, "Draft"},
		{"GET", "/admin/api/graph", 200, `"edges"`},
		{"GET", "/unknown", 404, ""},
		{"GET", "/admin/api/vault", 200, `"notes"`},
		{"GET", "/admin/api/note?path=" + url.QueryEscape("欢迎.md"), 200, "Hello"},
		{"GET", "/admin/api/note?path=missing.md", 404, "笔记不存在"},
		{"GET", "/admin/api/note?path=..%2Foutside.md", 404, "笔记不存在"},
		{"GET", "/admin/api/note?path=.hidden.md", 404, "笔记不存在"},
		{"GET", "/admin/api/note?path=settings.json", 404, "笔记不存在"},
		{"GET", "/admin/api/asset?path=photo.svg", 200, "<svg"},
		{"GET", "/admin/api/asset?path=.hidden.md", 404, ""},
		{"GET", "/admin/api/asset?path=other.md", 404, ""},
		{"PUT", "/admin/api/vault", 405, ""},
		{"POST", "/admin/api/graph", 405, ""},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.contains) {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
			if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing response headers")
			}
		})
	}
}

func TestNoteResponseAndRefresh(t *testing.T) {
	app, dir := appForTest(t)
	handler := testHandler(t, app)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/admin/api/note?path="+url.QueryEscape("欢迎.md"), nil))
	var data struct {
		Source string `json:"source"`
		HTML   string `json:"html"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data.Source != "# Hello\n\n[[other]]" || !strings.Contains(data.HTML, "note=other.md") || data.Title != "欢迎" {
		t.Fatalf("unexpected response: %+v", data)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.md"), []byte("# New"), 0644); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/admin/api/vault", nil))
	var snapshot vault.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil || len(snapshot.Notes) != 3 {
		t.Fatalf("refresh failed: %+v, %v", snapshot, err)
	}
	if strings.Contains(w.Body.String(), ".hidden") || strings.Contains(w.Body.String(), "settings.json") {
		t.Fatal("hidden and unsupported files must not appear in the API")
	}
}

func TestConcurrentReadsDoNotModifyNotes(t *testing.T) {
	app, dir := appForTest(t)
	handler := testHandler(t, app)
	var group sync.WaitGroup
	for i := 0; i < 12; i++ {
		group.Go(func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("GET", "/admin/api/note?path="+url.QueryEscape("欢迎.md"), nil))
			if w.Code != http.StatusOK {
				t.Errorf("request failed: %d", w.Code)
			}
		})
	}
	group.Wait()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 5 {
		t.Fatal("requests should not create files")
	}
	b, err := os.ReadFile(filepath.Join(dir, "欢迎.md"))
	if err != nil || string(b) != "# Hello\n\n[[other]]" {
		t.Fatal("requests should not modify source")
	}
}

func TestAssetRange(t *testing.T) {
	app, _ := appForTest(t)
	r := httptest.NewRequest("GET", "/admin/api/asset?path=photo.svg", nil)
	r.Header.Set("Range", "bytes=0-3")
	w := httptest.NewRecorder()
	testHandler(t, app).ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "<svg" {
		t.Fatalf("range response: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("direct asset access must not execute scripts")
	}
}

func TestNoteSizeLimit(t *testing.T) {
	app, dir := appForTest(t)
	f, err := os.Create(filepath.Join(dir, "large.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(vault.MaxNoteSize + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	w := httptest.NewRecorder()
	testHandler(t, app).ServeHTTP(w, httptest.NewRequest("GET", "/admin/api/note?path=large.md", nil))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected size limit, got %d", w.Code)
	}
}

func TestDemoVaultHTTP(t *testing.T) {
	const dir = "../../demo-vault"
	rt := configuredRuntime(t, dir, t.TempDir())
	cookie := testSession(rt.app)
	get := func(path string) *httptest.ResponseRecorder { return runtimeRequest(rt, "GET", path, cookie, nil) }
	snapshot := decodePageResponse[vault.Snapshot](t, get("/admin/api/vault"), 200)
	if len(snapshot.Notes) == 0 {
		t.Fatal("demo vault is empty")
	}
	for _, note := range snapshot.Notes {
		response := get("/admin/api/note?" + url.Values{"path": {note.Path}}.Encode())
		result := decodePageResponse[struct{ Source string }](t, response, 200)
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(note.Path)))
		if err != nil || result.Source != string(raw) {
			t.Fatalf("source mismatch for %q: %v", note.Path, err)
		}
	}
	graph := decodePageResponse[struct{ Nodes []struct{ Kind string } }](t, get("/admin/api/graph"), 200)
	count := 0
	for _, node := range graph.Nodes {
		if node.Kind == "note" {
			count++
		}
	}
	if count != len(snapshot.Notes) {
		t.Fatalf("graph has %d notes, want %d", count, len(snapshot.Notes))
	}
}
