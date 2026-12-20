package web

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"obblog/internal/publication"
)

func TestThemeViewFailuresStayLocal(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	root := filepath.Join(data, "themes", "local")
	for _, dir := range []string{"partials", "page-templates"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("theme.json", `{"name":"Local","version":"1","apiVersion":2,"menus":[{"id":"primary","label":"Top"}],"postFields":[{"id":"series","type":"text","label":"Series","default":"Local series"}],"pageTemplates":[{"id":"timeline","label":"Time","layout":"full","fields":[{"id":"showWords","label":"Count","type":"boolean","default":true}]}]}`)
	for i := range 40 {
		write(fmt.Sprintf("partials/n%d.txt", i), "{{")
		write(fmt.Sprintf("partials/block%d.html", i), `unused`)
	}
	write("partials/shared.html", `{{define "shared"}}first{{end}}`)
	write("index.html", `home {{template "shared" .}}`)
	write("page.html", `ordinary {{.Content}}`)
	write("post.html", `article {{.Post.Title}}`)
	write("page-templates/timeline.html", `feature {{.Page.Fields.showWords}}`)
	write("archive.html", `archive {{.View}}`)
	write("404.html", `not found`)
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "local"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	post := publishForTest(t, a, "first.md", nil)
	if _, err := a.publications.CreatePage(publication.PageInput{Title: "History", Slug: "history", Source: "Keep this text", Template: "local/timeline"}); err != nil {
		t.Fatal(err)
	}
	check := func(path string, status int, token string) {
		t.Helper()
		w := publicGet(a, path)
		if w.Code != status || !strings.Contains(w.Body.String(), token) {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	check("/", 200, "home first")
	check("/pages/history", 200, "feature true")
	write("404.html", `{{if`)
	write("post.html", `{{.PrivateSettings}}`)
	write("category.html", `{{.Unknown}}`)
	write("page-templates/timeline.html", `{{`)
	check("/", 200, "home first")
	check("/not-here", 404, "404")
	check(post.URL, 200, "Complete article body")
	check("/archives?category=go", 200, "archive category")
	check("/pages/history", 200, "ordinary <p>Keep this text")
	check("/api/pages", 200, `"showWords":true`)
	check("/api/pages/history", 200, `"showWords":true`)
	check("/api/posts", 200, "Local series")
	check("/api/menus/primary", 200, "/pages/history")
	if w := editRequest(h, "GET", "/admin/theme-preview/local?path=/404", nil); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	write("partials/shared.html", `{{define "shared"}}other{{end}}`)
	check("/", 200, "home other")
	write("index.html", `next {{template "shared" .}}`)
	check("/", 200, "next other")
	write("404.html", `fixed`)
	check("/missing", 404, "fixed")
	write("page-templates/timeline.html", `again {{.Page.Fields.showWords}}`)
	check("/pages/history", 200, "again true")
}

func TestThemeSettingsEvolution(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	root := filepath.Join(data, "themes", "schema")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("theme.json", `{"name":"Schema","version":"1","apiVersion":2,"settings":"settings.json"}`)
	for _, view := range themeViews {
		write(view+".html", `{{.Options.keep}}|{{.Options.change}}`)
	}
	const old = `{"groups":[{"id":"basic","title":"Settings","fields":[{"id":"keep","label":"Keep","type":"boolean","default":true},{"id":"change","label":"Change","type":"text","default":"old"},{"id":"removed","label":"Gone","type":"text","default":"legacy"},{"id":"cards","label":"Cards","type":"repeater","maxItems":50,"default":[],"fields":[{"id":"title","type":"text","label":"Title","default":""},{"id":"deleted","type":"text","label":"Old","default":""}]}]}]}`
	write("settings.json", old)
	initial := readThemeSettings(t, h, "schema")
	const api = "/admin/api/themes/schema/settings"
	save := func(rev string, values any, code int) themeSettingsResponse {
		t.Helper()
		w := editRequest(h, "PUT", api, map[string]any{"revision": rev, "values": values})
		if w.Code != code {
			t.Fatal(w.Code, w.Body.String())
		}
		if code == 200 {
			return decodePageResponse[themeSettingsResponse](t, w, 200)
		}
		return themeSettingsResponse{}
	}
	saved := save(initial.Revision, map[string]any{"keep": false, "change": "prior", "cards": []any{map[string]any{"title": "Hello", "deleted": "hidden"}}}, 200)
	next := strings.Replace(old, `"type":"text","default":"old"`, `"type":"number","default":7`, 1)
	next = strings.Replace(next, `"id":"removed"`, `"id":"added"`, 1)
	next = strings.Replace(next, `"id":"deleted"`, `"id":"fresh"`, 1)
	write("settings.json", next)
	projected := readThemeSettings(t, h, "schema")
	if projected.Values["keep"] != false || projected.Values["change"] != float64(7) || projected.Values["added"] != "legacy" || len(projected.Warnings) < 2 {
		t.Fatal(projected)
	}
	row := projected.Values["cards"].([]any)[0].(map[string]any)
	if row["title"] != "Hello" || row["fresh"] != "" || len(row) != 2 {
		t.Fatal(row)
	}
	if _, ok := projected.Values["removed"]; ok {
		t.Fatal(projected)
	}
	save(saved.Revision, saved.Values, 409)
	save(projected.Revision, saved.Values, 400)
	if w := editRequest(h, "POST", "/admin/theme-preview/schema", map[string]any{"revision": projected.Revision, "values": projected.Values}); w.Code != 200 || w.Body.String() != "false|7" {
		t.Fatal(w.Code, w.Body.String())
	}
	write("settings.json", old)
	if restored := readThemeSettings(t, h, "schema"); restored.Revision != saved.Revision || restored.Values["change"] != "prior" {
		t.Fatal("read changed saved settings", restored)
	}
	write("settings.json", next)
	if updated := save(projected.Revision, projected.Values, 200); len(updated.Warnings) != 0 {
		t.Fatal(updated)
	}
}

func TestCachedThemeRequestsKeepOwnQueriesAndDrafts(t *testing.T) {
	a, _, data := publishFixture(t)
	root := filepath.Join(data, "themes", "plain-journal")
	if err := os.CopyFS(root, os.DirFS("../../examples/themes/plain-journal")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(`{{.Options.showExcerpts}}:{{range recentPosts 1}}{{.Title}}{{end}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.publications.SetPublicTheme("plain-journal"); err != nil {
		t.Fatal(err)
	}
	publishForTest(t, a, "first.md", nil)
	h := testHandler(t, a)
	st := readThemeSettings(t, h, "plain-journal")
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			if i%2 == 0 {
				if w := publicGet(a, "/"); w.Body.String() != "true:First article" {
					t.Error(w.Body.String())
				}
				return
			}
			if w := editRequest(h, "POST", "/admin/theme-preview/plain-journal", map[string]any{"revision": st.Revision, "values": map[string]any{"showExcerpts": false}}); w.Body.String() != "false:First article" {
				t.Error(w.Body.String())
			}
		})
	}
	wg.Wait()
	if _, _, err := a.publications.SetWithChanges(a.vault, "first.md", false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if body := publicGet(a, "/").Body.String(); body != "true:" {
		t.Fatal(body)
	}
}
