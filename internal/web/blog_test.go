package web

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"obblog/internal/publication"
	"obblog/internal/vault"
)

const blogAPI = "/admin/api/blog"
const preferencesAPI = "/admin/api/preferences"

func TestBlogConfigRoundTripOutsideVault(t *testing.T) {
	a, dir, data := publishFixture(t)
	h := testHandler(t, a)
	current := decodePageResponse[blogConfig](t, editRequest(h, "GET", blogAPI, nil), 200)
	if current.BlogMetadata != publication.DefaultBlog().BlogMetadata || !slices.Equal(current.Accents, publication.Accents) || current.Vault != filepath.Base(dir) {
		t.Fatalf("invalid blog settings: %+v", current)
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta := publication.BlogMetadata{Title: "山间笔记", Description: "关于阅读与写作", Author: "Neko", Accent: publication.Accents[2], Theme: "dark", Footer: "© 山间笔记"}
	saved := decodePageResponse[blogConfig](t, editRequest(h, "POST", blogAPI, meta), 200)
	if saved.BlogMetadata != meta || reopenRuntime(t, data).app.publications.Metadata() != meta {
		t.Fatal("blog metadata did not persist")
	}
	if after, err := os.ReadDir(dir); err != nil || len(after) != len(before) {
		t.Fatal("saving metadata changed the notes directory")
	}
}

func TestBlogConfigRejectsInvalidValues(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	cases := []struct {
		name    string
		payload map[string]any
	}{
		{"empty title", map[string]any{"title": "  ", "accent": publication.Accents[0], "theme": "auto"}},
		{"unlisted accent", map[string]any{"title": "x", "accent": "#123456", "theme": "auto"}},
		{"css injection", map[string]any{"title": "x", "accent": "red;background:url(x)", "theme": "auto"}},
		{"unknown theme", map[string]any{"title": "x", "accent": publication.Accents[0], "theme": "sepia"}},
		{"bulk pages", map[string]any{"title": "x", "accent": publication.Accents[0], "theme": "auto", "pages": []any{}}},
		{"source", map[string]any{"title": "x", "accent": publication.Accents[0], "theme": "auto", "source": "not site metadata"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			response := editRequest(h, "POST", blogAPI, testCase.payload)
			if response.Code != 400 {
				t.Fatalf("want 400, got %d %s", response.Code, response.Body)
			}
		})
	}
	// A rejected save must leave the previous configuration untouched.
	current := decodePageResponse[blogConfig](t, editRequest(h, "GET", blogAPI, nil), 200)
	if current.Title != publication.DefaultBlog().Title {
		t.Fatalf("failed saves changed the configuration: %+v", current.BlogMetadata)
	}
}

func TestPublicSiteUsesBlogConfiguration(t *testing.T) {
	a, _, _ := publishFixture(t)
	first := publishForTest(t, a, "first.md", nil)
	payload := map[string]any{
		"title":       "CUSTOM_BLOG_TITLE",
		"description": "CUSTOM_DESCRIPTION",
		"author":      "CUSTOM_AUTHOR",
		"accent":      publication.Accents[1],
		"theme":       "light",
		"footer":      "CUSTOM_FOOTER",
	}
	if response := editRequest(testHandler(t, a), "POST", blogAPI, payload); response.Code != 200 {
		t.Fatalf("save blog: %d %s", response.Code, response.Body)
	}

	pageRequest := map[string]string{"slug": "about", "title": "ABOUT_PAGE", "source": "## ABOUT_SECTION\n\nPage body with [[first|a link]]."}
	if w := editRequest(testHandler(t, a), "POST", "/admin/api/pages", pageRequest); w.Code != 201 {
		t.Fatalf("create page: %d %s", w.Code, w.Body.String())
	}

	index := publicGet(a, "/")
	body := index.Body.String()
	for _, want := range []string{"CUSTOM_BLOG_TITLE", "CUSTOM_DESCRIPTION", "CUSTOM_FOOTER", `data-theme="light"`, "/theme.css", "/pages/about"} {
		if !strings.Contains(body, want) {
			t.Errorf("index missing %q", want)
		}
	}

	post := publicGet(a, first.URL)
	if post.Code != 200 {
		t.Fatalf("post: %d", post.Code)
	}
	postBody := post.Body.String()
	for _, want := range []string{"CUSTOM_BLOG_TITLE", "CUSTOM_AUTHOR", `data-theme="light"`} {
		if !strings.Contains(postBody, want) {
			t.Errorf("post missing %q", want)
		}
	}

	page := publicGet(a, "/pages/about")
	if page.Code != 200 {
		t.Fatalf("page: %d %s", page.Code, page.Body)
	}
	pageBody := page.Body.String()
	for _, want := range []string{"ABOUT_PAGE", "ABOUT_SECTION", first.URL} {
		if !strings.Contains(pageBody, want) {
			t.Errorf("page missing %q", want)
		}
	}

	if missing := publicGet(a, "/pages/unknown"); missing.Code != 404 {
		t.Fatalf("unknown page must 404, got %d", missing.Code)
	}
}

func TestSettingsAPIsRequireAuthentication(t *testing.T) {
	a, _ := appForTest(t)
	h := a.Handler()
	for _, path := range []string{blogAPI, preferencesAPI} {
		for _, method := range []string{"GET", "POST"} {
			if w := editRequest(h, method, path, nil); w.Code != 401 {
				t.Fatalf("%s %s without a session: %d", method, path, w.Code)
			}
		}
	}
}

func TestResolvePublishedMirrorsVaultPreference(t *testing.T) {
	entries := map[string]*vault.Entry{
		"a/笔记.md":  {Name: "笔记.md", Path: "a/笔记.md", Kind: "note"},
		"b/笔记.md":  {Name: "笔记.md", Path: "b/笔记.md", Kind: "note"},
		"a/唯一.md":  {Name: "唯一.md", Path: "a/唯一.md", Kind: "note"},
		"深/层/独.md": {Name: "独.md", Path: "深/层/独.md", Kind: "note"},
	}
	cases := []struct {
		target string
		path   string
	}{
		{"a/笔记.md", "a/笔记.md"}, // exact path wins even when ambiguous by suffix
		{"a/唯一", "a/唯一.md"},    // implicit .md
		{"独", "深/层/独.md"},      // unique suffix
		{"笔记", ""},             // two matches: unresolved rather than arbitrary
		{"missing", ""},
		{"", ""},
		{"/abs", ""},
	}
	for _, testCase := range cases {
		got := resolvePublished(entries, testCase.target)
		path := ""
		if got != nil {
			path = got.Path
		}
		if path != testCase.path {
			t.Errorf("resolve(%q) = %q, want %q", testCase.target, path, testCase.path)
		}
	}
}

func TestPreferencesRoundTrip(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	defaults := decodePageResponse[[]publication.Preference](t, editRequest(h, "GET", preferencesAPI, nil), 200)
	changed := make(map[string]bool)
	for _, pref := range defaults {
		if _, duplicate := changed[pref.Key]; duplicate || pref.Key == "" || pref.Label == "" || pref.Section == "" || pref.Value != pref.Default {
			t.Fatalf("invalid preference: %+v", pref)
		}
		changed[pref.Key] = !pref.Default
	}
	if _, ok := changed["editor.confirmDiscard"]; !ok {
		t.Fatal("missing draft prompt preference")
	}
	saved := decodePageResponse[[]publication.Preference](t, editRequest(h, "POST", preferencesAPI, map[string]any{"values": changed}), 200)
	if len(saved) != len(changed) {
		t.Fatal("preference list changed")
	}
	for _, pref := range saved {
		if want, ok := changed[pref.Key]; !ok || pref.Value != want {
			t.Fatalf("preference not saved: %+v", pref)
		}
	}
	for _, payload := range []map[string]any{{"values": map[string]bool{"no.such.option": true}}, {}} {
		if w := editRequest(h, "POST", preferencesAPI, payload); w.Code != 400 {
			t.Fatalf("invalid preferences accepted: %d", w.Code)
		}
	}
	if !slices.Equal(reopenRuntime(t, data).app.publications.Preferences(), saved) {
		t.Fatal("preferences changed after restart")
	}
}

func TestBlogPaletteChangesLeaveAdminUnchanged(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	paths := []string{"/admin/", "/admin/login", "/admin/settings", "/admin/palette.css"}
	before := make(map[string]string, len(paths))
	for _, path := range paths {
		w := editRequest(h, "GET", path, nil)
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		before[path] = w.Body.String()
	}
	meta := a.publications.Metadata()
	meta.Theme, meta.Accent = "dark", publication.Accents[1]
	if w := editRequest(h, "POST", "/admin/api/blog", meta); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for _, path := range paths {
		if w := editRequest(h, "GET", path, nil); w.Code != 200 || w.Body.String() != before[path] {
			t.Errorf("changing the public blog palette altered %s", path)
		}
	}
	if !strings.Contains(publicGet(a, "/").Body.String(), `data-theme="dark"`) || !strings.Contains(publicGet(a, "/theme.css").Body.String(), meta.Accent) {
		t.Fatal("public blog did not apply its own palette")
	}
}

func TestBlogSettingsNeverReturnPageContent(t *testing.T) {
	a, _, _ := publishFixture(t)
	handler := testHandler(t, a)
	if w := editRequest(handler, "POST", "/admin/api/pages", map[string]string{"slug": "about", "title": "Standalone", "source": "SENSITIVE_PAGE_BODY"}); w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	meta := a.publications.Metadata()
	meta.Title = "Site metadata"
	for _, method := range []string{"GET", "POST"} {
		w := editRequest(handler, method, blogAPI, meta)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, `"pages"`) || strings.Contains(body, `"source"`) || strings.Contains(body, "SENSITIVE_PAGE_BODY") {
			t.Fatalf("site metadata endpoint: %d %s", w.Code, w.Body)
		}
	}
	if w := editRequest(handler, "GET", "/admin/api/pages/about", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "SENSITIVE_PAGE_BODY") {
		t.Fatal("saving metadata erased the standalone page")
	}
}

// TestHealthEndpointReportsReadiness covers the endpoint the container health
// check polls; it must not require a session or leak vault contents.
func TestHealthEndpointReportsReadiness(t *testing.T) {
	a, _, _ := publishFixture(t)
	w := publicGet(a, "/healthz")
	if w.Code != 200 {
		t.Fatalf("healthz: %d %s", w.Code, w.Body)
	}
	if body := strings.TrimSpace(w.Body.String()); body != "ok" {
		t.Errorf("healthz body = %q, want ok", body)
	}
}
