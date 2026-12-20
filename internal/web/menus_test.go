package web

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/publication"
)

const menuEditorURL = "/admin/api/menus"

type menuEditorSnapshot struct {
	menuUpdate
	Limits    map[string]int          `json:"limits"`
	Locations []menuLocation          `json:"locations"`
	Targets   map[string][]menuChoice `json:"targets"`
}

func menuEditorRequest(t *testing.T, h http.Handler, update *menuUpdate) menuEditorSnapshot {
	t.Helper()
	method := "GET"
	if update != nil {
		method = "PUT"
	}
	state := decodePageResponse[menuEditorSnapshot](t, editRequest(h, method, menuEditorURL, update), 200)
	if state.Revision == "" || state.Theme == "" || state.Locations == nil || state.Bindings == nil || state.Menus == nil {
		t.Fatalf("incomplete editor state: %+v", state)
	}
	for key, want := range map[string]int{"menus": 32, "locations": 32, "items": 128, "depth": 5} {
		if state.Limits[key] != want {
			t.Fatalf("wrong editor limit: %s=%d, want %d", key, state.Limits[key], want)
		}
	}
	for _, key := range []string{"post", "page", "tag", "category"} {
		if state.Targets[key] == nil {
			t.Fatal("missing target list", key)
		}
	}
	return state
}

func menuAt(t *testing.T, a *App, id string) []themeMenuItem {
	t.Helper()
	w := publicGet(a, "/api/menus/"+id)
	out := decodePageResponse[struct{ Items []themeMenuItem }](t, w, 200)
	if out.Items == nil {
		t.Fatal("null items instead of an array")
	}
	for _, bad := range []string{`"revision"`, `"target"`, `"type"`, `"bindings"`, `"path"`, `"source"`, "PRIVATE_", "first.md", "/admin/"} {
		if strings.Contains(w.Body.String(), bad) {
			t.Fatalf("private data in menu: %s", w.Body.String())
		}
	}
	return out.Items
}

func TestMenuAPITargetsAndWithdrawal(t *testing.T) {
	a, dir, data := publishFixture(t)
	h := testHandler(t, a)
	for _, method := range []string{"GET", "PUT"} {
		if w := editRequest(a.Handler(), method, menuEditorURL, nil); w.Code != 401 {
			t.Fatal("unprotected menu administration", w.Code)
		}
	}
	if w := publicGet(a, "/api/menus/unknown"); w.Code != 404 {
		t.Fatal("unknown location resolved", w.Code)
	}
	if items := menuAt(t, a, "primary"); len(items) != 0 {
		t.Fatal(items)
	}
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte("---\ntitle: Example\ntags: ['Go & web']\ncategories: [技术]\n---\nText"), 0600); err != nil {
		t.Fatal(err)
	}
	post := publishForTest(t, a, "first.md", nil)
	page, err := a.publications.CreatePage(publication.PageInput{Slug: "about", Title: "About", Source: "PRIVATE_PAGE_SOURCE"})
	if err != nil {
		t.Fatal(err)
	}
	if items := menuAt(t, a, "primary"); len(items) != 1 || items[0].URL != "/pages/about" || items[0].Children == nil {
		t.Fatal(items)
	}
	if items := menuAt(t, a, "footer"); len(items) != 0 {
		t.Fatal(items)
	}
	state := menuEditorRequest(t, h, nil)
	for key, want := range map[string]string{"post": post.ID, "page": "about", "tag": "Go & web", "category": "技术"} {
		if choices := state.Targets[key]; len(choices) != 1 || choices[0].Value != want {
			t.Fatal(key, choices)
		}
	}
	if state.Theme != "default" || len(state.Menus) != 0 || len(state.Bindings) != 0 {
		t.Fatal(state)
	}
	state.Menus = []publication.Menu{{ID: "main", Name: "PRIVATE_MENU_NAME", Items: []publication.MenuItem{
		{Title: "Home", Type: "home", Children: []publication.MenuItem{
			{Title: "Published", Type: "post", Target: post.ID, Children: []publication.MenuItem{{Title: "Nested", Type: "external", Target: "https://example.org/page", Children: []publication.MenuItem{}}}},
			{Title: "Page", Type: "page", Target: "about", Children: []publication.MenuItem{}},
		}},
		{Title: "Tag", Type: "tag", Target: "Go & web", Children: []publication.MenuItem{}},
		{Title: "Category", Type: "category", Target: "技术", Children: []publication.MenuItem{}},
		{Title: "Archive", Type: "archive", Children: []publication.MenuItem{}},
	}}}
	state.Bindings["primary"] = "main"
	saved := menuEditorRequest(t, h, &state.menuUpdate)
	if saved.Revision == state.Revision || saved.Bindings["primary"] != "main" {
		t.Fatal(saved)
	}
	if w := editRequest(h, "PUT", menuEditorURL, state.menuUpdate); w.Code != 409 {
		t.Fatal("stale menu write", w.Code, w.Body.String())
	}
	items := menuAt(t, a, "primary")
	if len(items) != 4 || items[0].URL != "/" || items[3].URL != archivePath || len(items[0].Children) != 2 || items[0].Children[0].URL != post.URL || items[0].Children[1].URL != "/pages/about" || items[0].Children[0].Children[0].URL != "https://example.org/page" {
		t.Fatal(items)
	}
	for i, filter := range []string{"tag", "category"} {
		link, err := url.Parse(items[i+1].URL)
		if err != nil || link.Path != archivePath || link.Query().Get(filter) != state.Targets[filter][0].Value {
			t.Fatal(link, err)
		}
	}
	if _, _, err := a.publications.SetWithChanges(a.vault, "first.md", false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.publications.DeletePage(page.Slug, page.Summary().Revision); err != nil {
		t.Fatal(err)
	}
	if items := menuAt(t, a, "primary"); len(items) != 2 || len(items[0].Children) != 0 || items[1].URL != archivePath {
		t.Fatal("stale menu links", items)
	}
	reopened := reopenRuntime(t, data).app
	editor := testHandler(t, reopened)
	previous := menuEditorRequest(t, editor, nil)
	if len(previous.Targets["post"]) != 0 || len(previous.Targets["tag"]) != 0 || len(previous.Menus[0].Items) != 4 {
		t.Fatal(previous)
	}
	previous.Menus[0].Name = "Renamed"
	menuEditorRequest(t, editor, &previous.menuUpdate)
	if items := menuAt(t, reopened, "primary"); len(items) != 2 {
		t.Fatal(items)
	}
}

func TestMenuAPIThemeSwitchAndRebinding(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	if _, err := a.publications.CreatePage(publication.PageInput{Slug: "one", Title: "One"}); err != nil {
		t.Fatal(err)
	}
	state := menuEditorRequest(t, h, nil)
	state.Menus = []publication.Menu{{ID: "empty", Name: "Empty", Items: []publication.MenuItem{}}, {ID: "links", Name: "Links", Items: []publication.MenuItem{{Title: "Archive", Type: "archive", Children: []publication.MenuItem{}}}}}
	state.Bindings["primary"] = "empty"
	saved := menuEditorRequest(t, h, &state.menuUpdate)
	if items := menuAt(t, a, "primary"); len(items) != 0 {
		t.Fatal("explicit empty menu fell back to pages", items)
	}
	const theme = "menu-demo"
	root := filepath.Join(data, "themes", theme)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"theme.json": `{"name":"Demo","version":"1","apiVersion":2,"menus":[{"id":"mainbar","label":"Main"}]}`,
		"index.html": `<main>{{range .Menus.mainbar}}<a href="{{.URL}}">{{.Title}}</a>{{end}}</main>`, "post.html": `{{.Post.Title}}`, "page.html": `{{.Page.Title}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(id string) {
		t.Helper()
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	activate(theme)
	if w := editRequest(h, "PUT", menuEditorURL, saved.menuUpdate); w.Code != 409 {
		t.Fatal("old theme replaced bindings", w.Code)
	}
	if w := publicGet(a, "/api/menus/primary"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	other := menuEditorRequest(t, h, nil)
	if other.Theme != theme || len(other.Bindings) != 0 || len(other.Locations) != 1 || other.Locations[0].ID != "mainbar" || len(other.Menus) != 2 {
		t.Fatal(other)
	}
	other.Bindings["mainbar"] = "links"
	menuEditorRequest(t, h, &other.menuUpdate)
	if items := menuAt(t, a, "mainbar"); len(items) != 1 || items[0].URL != archivePath {
		t.Fatal(items)
	}
	if body := publicGet(a, "/").Body.String(); !strings.Contains(body, `href="/archives"`) {
		t.Fatal(body)
	}
	activate("default")
	previous := menuEditorRequest(t, h, nil)
	if previous.Bindings["primary"] != "empty" {
		t.Fatal(previous)
	}
	previous.Bindings = map[string]string{}
	previous.Menus = previous.Menus[:1]
	menuEditorRequest(t, h, &previous.menuUpdate)
	if got := menuAt(t, a, "primary"); len(got) != 1 || got[0].URL != "/pages/one" {
		t.Fatal(got)
	}
	activate(theme)
	if got := menuEditorRequest(t, h, nil); len(got.Bindings) != 0 || len(got.Menus) != 1 {
		t.Fatal(got)
	}
}

func TestMenuInvalidInput(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	state := menuEditorRequest(t, h, nil)
	for _, input := range []menuUpdate{
		{Theme: state.Theme, Menus: state.Menus, Bindings: state.Bindings},
		{Theme: state.Theme, Revision: state.Revision, Menus: state.Menus, Bindings: map[string]string{"primary": "absent"}},
		{Theme: state.Theme, Revision: state.Revision, Menus: []publication.Menu{{ID: "ok", Name: "Name", Items: []publication.MenuItem{}}}, Bindings: map[string]string{"unknown": "ok"}},
	} {
		if w := editRequest(h, "PUT", menuEditorURL, input); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if got := menuEditorRequest(t, h, nil); got.Revision != state.Revision {
		t.Fatal("failed update advanced revision")
	}
	for _, locations := range [][]menuLocation{{{ID: "a", Label: "Name"}, {ID: "a", Label: "Other"}}, {{ID: "123", Label: "Name"}}, {{ID: "good", Label: " "}}, {{ID: "ok", Label: strings.Repeat("a", 121)}}} {
		if validateMenuLocations(locations) == nil {
			t.Fatal(locations)
		}
	}
}

func TestMenuAPIPendingTargets(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	state := menuEditorRequest(t, h, nil)
	state.Menus = []publication.Menu{{ID: "ahead", Name: "Planned", Items: []publication.MenuItem{
		{Title: "Future page", Type: "page", Target: "future", Children: []publication.MenuItem{{Title: "Nested live link", Type: "home", Children: []publication.MenuItem{}}}},
		{Title: "Not yet public", Type: "post", Target: strings.Repeat("a", 32), Children: []publication.MenuItem{}},
		{Title: "Future tag", Type: "tag", Target: "future-tag", Children: []publication.MenuItem{}},
		{Title: "Future category", Type: "category", Target: "future-category", Children: []publication.MenuItem{}},
		{Title: "Archive", Type: "archive", Children: []publication.MenuItem{}},
	}}}
	state.Bindings["primary"] = "ahead"
	menuEditorRequest(t, h, &state.menuUpdate)
	a = reopenRuntime(t, data).app
	saved := menuEditorRequest(t, testHandler(t, a), nil)
	if len(saved.Menus) != 1 || len(saved.Menus[0].Items) != 5 || saved.Menus[0].Items[0].Target != "future" {
		t.Fatal(saved.Menus)
	}
	if items := menuAt(t, a, "primary"); len(items) != 1 || items[0].URL != archivePath {
		t.Fatal(items)
	}
	if body := publicGet(a, "/").Body.String(); strings.Contains(body, "Nested live link") || strings.Contains(body, "Future page") {
		t.Fatal("pending subtree leaked into HTML")
	}
	if _, err := a.publications.CreatePage(publication.PageInput{Slug: "future", Title: "Now available"}); err != nil {
		t.Fatal(err)
	}
	if items := menuAt(t, a, "primary"); len(items) != 2 || items[0].URL != "/pages/future" || len(items[0].Children) != 1 || items[0].Children[0].URL != "/" {
		t.Fatal(items)
	}
}

func TestMenuAPILimits(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	state := menuEditorRequest(t, h, nil)
	locations := make([]menuLocation, state.Limits["locations"])
	for i := range locations {
		locations[i] = menuLocation{ID: fmt.Sprintf("slot-%d", i), Label: "Slot"}
	}
	if err := validateMenuLocations(locations); err != nil {
		t.Fatal(err)
	}
	if err := validateMenuLocations(append(locations, menuLocation{ID: "extra", Label: "Extra"})); err == nil {
		t.Fatal("too many locations")
	}
	for i := 0; i < state.Limits["menus"]; i++ {
		state.Menus = append(state.Menus, publication.Menu{ID: fmt.Sprintf("nav-%d", i), Name: "Menu", Items: []publication.MenuItem{}})
	}
	items := []publication.MenuItem{}
	for i := 0; i < state.Limits["depth"]; i++ {
		items = []publication.MenuItem{{Title: "Home", Type: "home", Children: items}}
	}
	for i := state.Limits["depth"]; i < state.Limits["items"]; i++ {
		items = append(items, publication.MenuItem{Type: "archive", Title: "Archive", Children: []publication.MenuItem{}})
	}
	state.Menus[0].Items = items
	state.Bindings["primary"] = "nav-0"
	saved := menuEditorRequest(t, h, &state.menuUpdate)
	if len(saved.Menus) != state.Limits["menus"] {
		t.Fatal("menu limit truncated")
	}
	tree := menuAt(t, a, "primary")
	if len(tree) != len(items) {
		t.Fatal("root items truncated")
	}
	depth := 0
	for len(tree) > 0 {
		depth++
		tree = tree[0].Children
	}
	if depth != state.Limits["depth"] {
		t.Fatal("menu tree truncated")
	}
}
