package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/publication"
)

type widgetEditorResponse struct {
	Active         string                                  `json:"active"`
	Effective      string                                  `json:"effective"`
	FallbackReason string                                  `json:"fallbackReason"`
	Theme          string                                  `json:"theme"`
	Revision       string                                  `json:"revision"`
	Areas          []widgetArea                            `json:"areas"`
	Widgets        map[string][]publication.WidgetInstance `json:"widgets"`
	Catalog        []widgetTypeDef                         `json:"catalog"`
	Warnings       []string                                `json:"warnings"`
	Unavailable    map[string]string                       `json:"unavailable"`
	RuntimeErrors  map[string]string                       `json:"runtimeErrors"`
	Usage          map[string]int                          `json:"usage"`
	Limits         map[string]int                          `json:"limits"`
}

func installThemes(t *testing.T, data string) {
	t.Helper()
	for _, id := range []string{"plain-journal", "paper-notes"} {
		if err := os.CopyFS(filepath.Join(data, "themes", id), os.DirFS("../../examples/themes/"+id)); err != nil {
			t.Fatal(err)
		}
	}
}

func widgetEditor(t *testing.T, h http.Handler, theme string) widgetEditorResponse {
	t.Helper()
	w := editRequest(h, "GET", "/admin/api/widgets?theme="+theme, nil)
	if w.Code != 200 {
		t.Fatalf("widgets: %d %s", w.Code, w.Body.String())
	}
	var state widgetEditorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state.Theme != theme || state.Revision == "" || len(state.Areas) == 0 || len(state.Catalog) < 4 {
		t.Fatalf("invalid widgets state: %+v %v", state, err)
	}
	return state
}

func TestWidgetsSharedAcrossThemes(t *testing.T) {
	a, dir, data := publishFixture(t)
	installThemes(t, data)
	h := testHandler(t, a)
	if err := os.WriteFile(filepath.Join(dir, "tagged.md"), []byte("---\ntags: [Go, Web]\ncategories: [技术]\n---\n# Tagged article\n\nTagged body."), 0600); err != nil {
		t.Fatal(err)
	}
	first := publishForTest(t, a, "first.md", nil)
	publishForTest(t, a, "tagged.md", nil)
	if w := publicGet(a, "/admin/api/widgets"); w.Code != 401 {
		t.Fatal("widgets endpoint is public", w.Code)
	}
	if w := publicGet(a, "/admin/widgets.mjs"); w.Code != 401 {
		t.Fatal("widgets module is public", w.Code)
	}
	initial := widgetEditor(t, h, "plain-journal")
	if _, ok := initial.Widgets["sidebar"]; !ok {
		t.Fatal("declared area missing from editor data")
	}
	body := map[string]any{
		"revision": initial.Revision,
		"theme":    "plain-journal",
		"widgets": map[string]any{
			"sidebar": []any{
				map[string]any{"id": "w-author", "type": "author", "title": "关于我 <b>", "settings": map[string]any{
					"name": "Widget Author", "bio": "**BIO_MARKDOWN** <script>alert(1)</script> [archive](/archives)", "avatar": "https://example.org/avatar.png", "link": "/pages/about",
				}},
				map[string]any{"id": "w-recent", "type": "recent-posts", "title": "最近文章", "settings": map[string]any{"count": 5, "showDate": true}},
				map[string]any{"id": "w-tags", "type": "tag-cloud", "title": "标签", "settings": map[string]any{"limit": 20, "showCount": true}},
			},
			"post.after": []any{
				map[string]any{"id": "w-cats", "type": "categories", "title": "分类", "settings": map[string]any{"limit": 20, "showCount": true}},
			},
		},
	}
	saved := decodePageResponse[widgetEditorResponse](t, editRequest(h, "PUT", "/admin/api/widgets?theme="+initial.Theme, body), 200)
	if saved.Revision == initial.Revision || len(saved.Widgets["sidebar"]) != 3 || saved.Widgets["sidebar"][0].Title != "关于我 <b>" {
		t.Fatalf("saved widgets: %+v", saved)
	}
	if _, _, err := a.publications.Widgets(); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "PUT", "/admin/api/widgets?theme="+initial.Theme, body); w.Code != http.StatusConflict {
		t.Fatalf("stale widgets accepted: %d %s", w.Code, w.Body.String())
	}
	for name, patch := range map[string]func(map[string]any){
		"unknown area": func(input map[string]any) { input["widgets"] = map[string]any{"nope": []any{}} },
		"unknown type": func(input map[string]any) {
			input["widgets"] = map[string]any{"sidebar": []any{map[string]any{"id": "w-bad", "type": "not-a-widget", "title": "", "settings": map[string]any{}}}}
		},
		"missing site image": func(input map[string]any) {
			input["widgets"] = map[string]any{"sidebar": []any{map[string]any{"id": "w-bad", "type": "author", "title": "", "settings": map[string]any{"avatar": "/site-media/missing.png"}}}}
		},
	} {
		input := map[string]any{"revision": saved.Revision, "theme": "plain-journal"}
		patch(input)
		if w := editRequest(h, "PUT", "/admin/api/widgets?theme="+initial.Theme, input); w.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	index := publicGet(a, "/").Body.String()
	for _, want := range []string{"journal-widget", "BIO_MARKDOWN", "https://example.org/avatar.png", "Widget Author", "Tagged article", "Go", "关于我 &lt;b&gt;", `href="/pages/about"`} {
		if !strings.Contains(index, want) {
			t.Fatalf("plain index missing %q", want)
		}
	}
	for _, forbidden := range []string{"<script>alert(1)</script>", "not-a-widget"} {
		if strings.Contains(index, forbidden) {
			t.Fatalf("unsafe widget output %q", forbidden)
		}
	}
	post := publicGet(a, first.URL).Body.String()
	for _, want := range []string{"journal-post-widgets", "技术", "Tagged article"} {
		if !strings.Contains(post, want) {
			t.Fatalf("plain post missing %q", want)
		}
	}
	// The same site composition is reused by a theme with a different layout.
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "paper-notes"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	paper := publicGet(a, "/").Body.String()
	for _, want := range []string{"paper-widgets", "paper-widget-author", "BIO_MARKDOWN", "Tagged article", "Go"} {
		if !strings.Contains(paper, want) {
			t.Fatalf("paper index missing %q", want)
		}
	}
	if strings.Contains(paper, "journal-widget") {
		t.Fatal("paper theme used the plain journal layout")
	}
	paperPost := publicGet(a, first.URL).Body.String()
	if !strings.Contains(paperPost, "paper-widgets") || !strings.Contains(paperPost, "技术") {
		t.Fatal("paper post slot missing")
	}
	// Preview and theme settings previews do not write the widget revision.
	before, revision, err := a.publications.Widgets()
	if err != nil {
		t.Fatal(err)
	}
	_ = before
	if w := editRequest(h, "GET", "/admin/theme-preview/paper-notes?path=/", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "BIO_MARKDOWN") {
		t.Fatal("widget preview failed", w.Code)
	}
	if w := editRequest(h, "GET", "/admin/theme-preview/plain-journal?path=/", nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if _, after, err := a.publications.Widgets(); err != nil || after != revision {
		t.Fatal("preview changed widget configuration", after, revision)
	}
}

func TestWidgetFailureIsolationAndExplicitErrors(t *testing.T) {
	a, _, data := publishFixture(t)
	installThemes(t, data)
	h := testHandler(t, a)
	initial := widgetEditor(t, h, "paper-notes")
	body := map[string]any{"revision": initial.Revision, "theme": "paper-notes", "widgets": map[string]any{
		"sidebar": []any{map[string]any{"id": "w-author", "type": "author", "title": "About", "settings": map[string]any{"bio": "WIDGET_BODY"}}},
	}}
	decodePageResponse[widgetEditorResponse](t, editRequest(h, "PUT", "/admin/api/widgets?theme="+initial.Theme, body), 200)
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "paper-notes"}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	publishForTest(t, a, "first.md", nil)
	matches, err := filepath.Glob(filepath.Join(data, "publications", "*", "widgets.json"))
	if err != nil || len(matches) != 1 {
		t.Fatal(matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	areas := state["areas"].(map[string]any)
	list := areas["sidebar"].([]any)
	list[0].(map[string]any)["type"] = "removed-widget"
	broken, _ := json.Marshal(state)
	if err := os.WriteFile(matches[0], broken, 0600); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "GET", "/admin/api/widgets?theme=paper-notes", nil); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "小工具配置无效") {
		t.Fatalf("corrupt widget was hidden: %d %s", w.Code, w.Body.String())
	}
	page := publicGet(a, "/")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "First article") || strings.Contains(page.Body.String(), "WIDGET_BODY") {
		t.Fatalf("one broken widget affected the page: %d", page.Code)
	}
}

func TestWidgetAreaDeclarationValidation(t *testing.T) {
	base := `{"name":"Slots","version":"1.0.0","apiVersion":2,"widgetAreas":[{"id":"sidebar","label":"侧栏"},{"id":"post.after","label":"文章底部"}]}`
	if _, err := parseDeclaration("slots", []byte(base)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"name":"Slots","version":"1.0.0","apiVersion":2,"widgetAreas":[{"id":"sidebar","label":"侧栏"},{"id":"sidebar","label":"重复"}]}`,
		`{"name":"Slots","version":"1.0.0","apiVersion":2,"widgetAreas":[{"id":"Bad ID!","label":"侧栏"}]}`,
		`{"name":"Slots","version":"1.0.0","apiVersion":2,"widgetAreas":[{"id":"sidebar","label":""}]}`,
	} {
		if _, err := parseDeclaration("slots", []byte(invalid)); err == nil {
			t.Fatalf("invalid areas accepted: %s", invalid)
		}
	}
}

func TestBuiltinThemeWidgetSlots(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	post := publishForTest(t, a, "first.md", nil)
	initial := widgetEditor(t, h, "default")
	if len(initial.Areas) == 0 || initial.Areas[0].ID != "post.after" {
		t.Fatalf("builtin areas: %+v", initial.Areas)
	}
	body := map[string]any{"revision": initial.Revision, "theme": "default", "widgets": map[string]any{
		"footer":     []any{map[string]any{"id": "w-footer", "type": "author", "title": "Footer widget", "settings": map[string]any{"name": "Footer Author", "bio": "FOOTER_BIO"}}},
		"post.after": []any{map[string]any{"id": "w-after", "type": "tag-cloud", "title": "Tags", "settings": map[string]any{"limit": 5}}},
	}}
	decodePageResponse[widgetEditorResponse](t, editRequest(h, "PUT", "/admin/api/widgets?theme="+initial.Theme, body), 200)
	index := publicGet(a, "/").Body.String()
	if !strings.Contains(index, "site-widgets-footer") || !strings.Contains(index, "Footer Author") || !strings.Contains(index, "FOOTER_BIO") {
		t.Fatal("builtin footer slot missing")
	}
	article := publicGet(a, post.URL).Body.String()
	if !strings.Contains(article, `aria-label="文章扩展小工具"`) || !strings.Contains(article, "site-widget-terms") {
		t.Fatal("builtin post.after slot missing")
	}
}
