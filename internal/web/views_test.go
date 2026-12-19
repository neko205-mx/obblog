package web

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/publication"
)

func TestViewHierarchyAndPreviewIsolation(t *testing.T) {
	a, data, _ := queryFixture(t)
	h := testHandler(t, a)
	root := filepath.Join(data, "themes", "layout")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("theme.json", `{"name":"Layout","version":"1","apiVersion":2}`)
	for _, name := range []string{"index", "page", "post", "404"} {
		write(name+".html", `view={{.View}}`)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "layout"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	const preview = "/admin/theme-preview/layout?path="
	check := func(path string, status int, match string) {
		t.Helper()
		live := publicGet(a, path)
		candidate := editRequest(h, "GET", preview+url.QueryEscape(path), nil)
		if live.Code != status || candidate.Code != status || !strings.Contains(live.Body.String(), match) || !strings.Contains(candidate.Body.String(), match) {
			t.Fatalf("%s: %d %s / %d %s", path, live.Code, live.Body.String(), candidate.Code, candidate.Body.String())
		}
		if candidate.Header().Get("Content-Security-Policy") != siteCSP {
			t.Fatal("preview should use the same browser policy as the site")
		}
	}
	check("/archives?category=Group0", 200, "archive-heading")
	check("/author", 404, "view=404")
	meta := a.publications.Metadata()
	meta.Author = "Public Writer"
	if _, err := a.publications.SetBlog(meta); err != nil {
		t.Fatal(err)
	}
	write("archive.html", `general:{{.View}}/{{.Archive.Matches}}`)
	check("/archives?category=Group0", 200, "general:category/2")
	check("/archives?tag=go", 200, "general:tag/3")
	check("/archives?q=Alpha", 200, "general:search/1")
	check("/author", 200, "general:author/4")
	for _, view := range []string{"category", "tag", "search", "author"} {
		write(view+".html", `special-`+view+`:{{.View}}/{{.Site.Author}}`)
	}
	check("/archives?tag=go&category=Group0", 200, "special-category:category")
	check("/archives?tag=go", 200, "special-tag:tag")
	check("/archives?q=Alpha&tag=go&category=Group0", 200, "special-search:search")
	check("/author?page=2&limit=1", 200, "special-author:author/Public Writer")
	check("/archives", 200, "general:archive/4")
	check("/404", 404, "view=404")
	check("/posts/missing", 404, "view=404")
	check("/pages/missing", 404, "view=404")
	for _, path := range []string{"/archives?page=-1", "/?limit=101", "/author?limit=0", "/posts/missing?x=y"} {
		check(path, 400, "error")
	}
	if w := publicGet(a, "/unknown/path"); w.Code != 404 || w.Body.String() != "view=404" || w.Header().Get("Content-Security-Policy") != siteCSP {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/admin/", "/admin/api/blog", "/api/posts", "/install", "//example.org/", "https://example.org/", "/pages/%2e%2e", "/media/a/b", "/theme-assets/layout/x.css", "/healthz"} {
		w := editRequest(h, "GET", preview+url.QueryEscape(path), nil)
		if w.Code != 404 || strings.Contains(w.Body.String(), "view=") {
			t.Fatalf("preview accepted %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := editRequest(h, "GET", preview+"/&path=/admin/", nil); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := publicGet(a, "/api/unknown"); w.Code != 404 || strings.Contains(w.Body.String(), "view=") {
		t.Fatal(w.Code, w.Body.String())
	}
	write("404.html", `{{.Missing}}`)
	if w := publicGet(a, "/missing"); w.Code != 404 || !strings.Contains(w.Body.String(), "404") {
		t.Fatal("broken 404 did not fall back", w.Code, w.Body.String())
	}
}

func TestFullLayoutTimelineAndMissingTemplate(t *testing.T) {
	a, data, posts := queryFixture(t)
	h := testHandler(t, a)
	root := filepath.Join(data, "themes", "paper-notes")
	if err := os.CopyFS(root, os.DirFS("../../examples/themes/paper-notes")); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "theme.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	specs := config["pageTemplates"].([]any)
	for _, spec := range specs {
		item := spec.(map[string]any)
		if item["id"] == "timeline" {
			item["postsPerPage"] = 2
		}
	}
	write := func() {
		t.Helper()
		body, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	activate := func(id string) {
		t.Helper()
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	activate("paper-notes")
	catalog := decodePageResponse[struct{ Templates []pageTemplate }](t, editRequest(h, "GET", pagesAPI, nil), 200)
	var item pageTemplate
	for _, candidate := range catalog.Templates {
		if candidate.ID == "paper-notes/timeline" {
			item = candidate
		}
	}
	if item.Layout != "full" || len(item.Fields) != 1 || item.Source == "" {
		t.Fatal(item)
	}
	in := map[string]any{"title": "My chronology", "slug": "history", "template": item.ID, "source": "Lead body", "fieldTheme": "paper-notes", "fields": map[string]any{"showWords": false, "subtitle": "History description"}}
	draft := decodePageResponse[struct {
		PreviewHTML, HTML string
		FullPage          bool
	}](t, editRequest(h, "POST", pagesAPI+"/preview", in), 200)
	if !draft.FullPage || !strings.Contains(draft.PreviewHTML, "History description") || strings.Contains(draft.HTML, "timeline.css") || publicGet(a, "/pages/history").Code != 404 {
		t.Fatal(draft)
	}
	page := decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, in), 201)
	first := publicGet(a, page.URL)
	for _, body := range []string{first.Body.String(), draft.PreviewHTML} {
		if strings.Count(body, "<!doctype html>") != 1 || !strings.Contains(body, "/theme-assets/paper-notes/timeline.css") || !strings.Contains(body, "Lead body") || strings.Contains(body, "<small>") || !strings.Contains(body, "2025-01") || strings.Contains(body, posts[2].URL) {
			t.Fatal(body)
		}
	}
	if first.Code != 200 || first.Header().Get("Content-Security-Policy") != siteCSP {
		t.Fatal(first.Code, first.Header())
	}
	next := queryNav(t, first.Body.String(), "next")
	if next != "/pages/history?page=2" {
		t.Fatal(next)
	}
	last := publicGet(a, next).Body.String()
	if !strings.Contains(last, "2024-07") || !strings.Contains(last, "2023-02") || strings.Contains(last, posts[0].URL) || queryNav(t, last, "prev") != page.URL {
		t.Fatal(last)
	}
	const preview = "/admin/theme-preview/paper-notes?path="
	state := readThemeSettings(t, h, "paper-notes")
	for _, method := range []string{"GET", "POST"} {
		w := editRequest(h, method, preview+url.QueryEscape(next), map[string]any{"revision": state.Revision, "values": state.Values})
		if w.Code != 200 || !strings.Contains(w.Body.String(), posts[3].URL) || !strings.HasPrefix(queryNav(t, w.Body.String(), "prev"), preview) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, bad := range []string{"?page=0", "?limit=1", "?page=1&page=2"} {
		if publicGet(a, page.URL+bad).Code != 400 || editRequest(h, "GET", preview+url.QueryEscape(page.URL+bad), nil).Code != 400 {
			t.Fatal(bad)
		}
	}
	if strings.Contains(publicGet(a, "/").Body.String(), "timeline.css") || publicGet(a, "/theme-assets/paper-notes/timeline.css").Code != 200 {
		t.Fatal("stylesheet scope")
	}
	// The local field is not a field on other pages.
	bad := map[string]any{"title": "Other", "slug": "other", "source": "X", "fieldTheme": "paper-notes", "fields": map[string]any{"showWords": true}}
	if editRequest(h, "POST", pagesAPI, bad).Code != 400 {
		t.Fatal("local field escaped template")
	}
	activate("default")
	if body := publicGet(a, page.URL).Body.String(); strings.Contains(body, "timeline.css") || !strings.Contains(body, "Lead body") {
		t.Fatal(body)
	}
	activate("paper-notes")
	delete(config, "pageTemplates")
	write()
	in["source"] = "Edited while missing"
	in["revision"] = page.Revision
	in["fields"] = map[string]any{"subtitle": "Changed"}
	updated := decodePageResponse[pageDetail](t, editRequest(h, "PUT", pagesAPI+"/history", in), 200)
	if updated.Template != page.Template || !strings.Contains(publicGet(a, page.URL).Body.String(), "Edited while missing") {
		t.Fatal(updated)
	}
	config["pageTemplates"] = specs
	write()
	got := decodePageResponse[pageDetail](t, editRequest(h, "GET", pagesAPI+"/history", nil), 200)
	if got.Fields["showWords"] != false || got.Fields["subtitle"] != "Changed" {
		t.Fatal(got)
	}
	if w := publicGet(a, "/author"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestMenuBindingsOnBuiltinFallback(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	if err := os.CopyFS(filepath.Join(data, "themes", "plain-journal"), os.DirFS("../../examples/themes/plain-journal")); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	state := menuEditorRequest(t, h, nil)
	state.Menus = []publication.Menu{{ID: "nav", Name: "Top", Items: []publication.MenuItem{{Title: "Root item", Type: "home", Children: []publication.MenuItem{{Title: "Child item", Type: "archive", Children: []publication.MenuItem{}}}}}}}
	state.Bindings["primary"] = "nav"
	menuEditorRequest(t, h, &state.menuUpdate)
	for _, path := range []string{"/", "/archives", "/missing"} {
		body := publicGet(a, path).Body.String()
		if !strings.Contains(body, "Child item") || !strings.Contains(body, "Root item") {
			t.Fatal(path, body)
		}
	}
}
