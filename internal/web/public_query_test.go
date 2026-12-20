package web

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"obblog/internal/publication"
)

// Two equal publication dates exercise the ID tie-breaker. One UTC date
// belongs to the following year in the public blog's time zone.
func queryFixture(t *testing.T) (*App, string, []publicationInfo) {
	t.Helper()
	a, vault, data := publishFixture(t)
	var posts []publicationInfo
	for i, title := range []string{"Gamma", "Beta", "Alpha", "Delta"} {
		name := fmt.Sprintf("query-%d.md", i)
		date := []string{"2024-12-31T17:00:00Z", "2024-12-31T17:00:00Z", "2024-07-01", "2023-02-15"}[i]
		tag := []string{"GO", "Go", "go", "unrelated"}[i]
		body := fmt.Sprintf("---\ntitle: %s\ndate: %s\ntags: [%s]\ncategories: [Group%d]\nsecret: PRIVATE_META\n---\n\nUniqueBody%d\n\n%%%% PRIVATE_COMMENT %%%%\n", title, date, tag, i/2, i)
		if err := os.WriteFile(filepath.Join(vault, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		posts = append(posts, publishForTest(t, a, name, nil))
	}
	return a, data, posts
}

func queryNav(t *testing.T, body, rel string) string {
	t.Helper()
	m := regexp.MustCompile(`rel="` + rel + `" href="([^"]+)"`).FindStringSubmatch(body)
	if len(m) == 0 {
		t.Fatalf("missing %s link in %s", rel, body)
	}
	return html.UnescapeString(m[1])
}

func TestPostQueryPaginationAndVisibility(t *testing.T) {
	a, _, posts := queryFixture(t)
	filter := "tag=GO&orderBy=title&order=asc&limit=2"
	first := decodePageResponse[postResult](t, publicGet(a, "/api/posts?"+filter), 200)
	if first.Total != 3 || first.TotalPages != 2 || len(first.Items) != 2 || first.Items[0].ID != posts[2].ID || first.Items[1].ID != posts[1].ID || first.Items[0].Excerpt != "UniqueBody2" || first.PrevURL != "" {
		t.Fatalf("bad first page: %+v", first)
	}
	last := decodePageResponse[postResult](t, publicGet(a, first.NextURL), 200)
	if last.Page != 2 || len(last.Items) != 1 || last.Items[0].URL != posts[0].URL || last.NextURL != "" || last.PrevURL == "" {
		t.Fatalf("bad last page: %+v", last)
	}
	for _, path := range []string{"/", "/archives"} {
		body := publicGet(a, path+"?"+filter).Body.String()
		i, j := strings.Index(body, posts[2].URL), strings.Index(body, posts[1].URL)
		if i < 0 || j <= i || strings.Contains(body, posts[0].URL) || strings.Contains(body, `rel="prev"`) {
			t.Fatal(body)
		}
		next := queryNav(t, body, "next")
		u, err := url.Parse(next)
		if err != nil || u.Path != path || u.Query().Get("tag") != "GO" || u.Query().Get("orderBy") != "title" || u.Query().Get("page") != "2" {
			t.Fatal(next, err)
		}
		body = publicGet(a, next).Body.String()
		if !strings.Contains(body, posts[0].URL) || strings.Contains(body, posts[1].URL) || strings.Contains(body, `rel="next"`) {
			t.Fatal(body)
		}
		if prev := queryNav(t, body, "prev"); !strings.Contains(publicGet(a, prev).Body.String(), posts[2].URL) {
			t.Fatal(prev)
		}
	}
	archive := decodePageResponse[struct {
		Years             []archiveYear
		Total, TotalPages int
	}](t, publicGet(a, "/api/archives?"+filter), 200)
	if archive.Total != 3 || archive.TotalPages != 2 || len(archive.Years) != 2 || archive.Years[0].Posts[0].ID != posts[2].ID {
		t.Fatal(archive)
	}
	byDate := decodePageResponse[postResult](t, publicGet(a, "/api/posts?year=2025&month=1&category=group0&q=go"), 200)
	if byDate.Total != 2 || byDate.Items[0].ID >= byDate.Items[1].ID {
		t.Fatal(byDate)
	}
	selected := decodePageResponse[postResult](t, publicGet(a, "/api/posts?orderBy=updated&include="+posts[1].ID+","+posts[2].ID+"&exclude="+posts[1].ID), 200)
	if selected.Total != 1 || selected.Items[0].ID != posts[2].ID {
		t.Fatal(selected)
	}
	for _, raw := range []string{"page=0", "page=1000001", "limit=-1", "limit=101", "limit=2&limit=1", "year=0", "month=13", "orderBy=private", "order=x", "include=private.md", "exclude=123", "q=%ff", "q=%zz", "foo=1"} {
		for _, path := range []string{"/", "/archives", "/api/posts", "/api/archives"} {
			if w := publicGet(a, path+"?"+raw); w.Code != 400 {
				t.Fatalf("%s?%s returned %d", path, raw, w.Code)
			}
		}
	}
	for _, raw := range []string{"page=999", "q=unlisted"} {
		got := decodePageResponse[postResult](t, publicGet(a, "/api/posts?"+raw), 200)
		if got.Items == nil || len(got.Items) != 0 || got.NextURL != "" || got.PrevURL != "" {
			t.Fatal(got)
		}
	}
}

func TestPublicDetailAPIAndWithdrawal(t *testing.T) {
	a, _, posts := queryFixture(t)
	page := decodePageResponse[pageDetail](t, editRequest(testHandler(t, a), "POST", pagesAPI, map[string]string{"title": "About", "slug": "about", "source": "---\nkey: PRIVATE_META\n---\n## Heading\n\nVisible page %% PRIVATE_COMMENT %%"}), 201)
	for _, path := range []string{"/api/posts", "/api/archives", "/api/tags", "/api/categories", "/api/stats", "/api/pages", "/api" + page.URL, "/api" + posts[2].URL} {
		w := publicGet(a, path)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
			t.Fatal(path, w.Code)
		}
		for _, bad := range []string{"PRIVATE_", "query-2.md", `"source"`, `"path"`, `"references"`, `"assets"`, `"revision"`, `"template"`} {
			if strings.Contains(w.Body.String(), bad) {
				t.Fatalf("%s leaked %q: %s", path, bad, w.Body.String())
			}
		}
	}
	stats := decodePageResponse[archiveStats](t, publicGet(a, "/api/stats"), 200)
	if stats.Posts != 4 || stats.Tags != 2 || stats.Categories != 2 {
		t.Fatal(stats)
	}
	pg := decodePageResponse[struct {
		Page themePage
		HTML string
	}](t, publicGet(a, "/api/pages/about"), 200)
	if pg.Page.URL != page.URL || !strings.Contains(pg.HTML, "Visible page") {
		t.Fatal(pg)
	}
	type detail struct {
		Post                   themePost
		PreviousPost, NextPost *themePost
		HTML                   string
	}
	got := decodePageResponse[detail](t, publicGet(a, "/api"+posts[2].URL), 200)
	if got.Post.ID != posts[2].ID || !strings.Contains(got.HTML, "UniqueBody2") || got.PreviousPost == nil || got.PreviousPost.ID != posts[3].ID || got.NextPost == nil {
		t.Fatal(got)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if w := publicGet(a, "/api"+posts[2].URL); w.Code != 200 {
		t.Fatal("offline public copy failed", w.Code)
	}
	if _, _, err := a.publications.SetWithChanges(nil, "query-2.md", false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/pages/missing", "/api" + posts[2].URL, posts[2].URL} {
		if w := publicGet(a, path); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	for _, path := range []string{"/api/posts", "/api/archives", "/api" + posts[3].URL, "/archives", "/", "/api/search?q=UniqueBody2"} {
		w := publicGet(a, path)
		if w.Code != 200 || strings.Contains(w.Body.String(), posts[2].ID) || strings.Contains(w.Body.String(), "UniqueBody2") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}

func TestRelatedPostsAPI(t *testing.T) {
	a, _, posts := queryFixture(t)
	path := "/api" + posts[0].URL + "/related"
	first := decodePageResponse[postResult](t, publicGet(a, path+"?limit=1"), 200)
	if first.Total != 2 || len(first.Items) != 1 || first.Items[0].ID != posts[1].ID || !strings.HasPrefix(first.NextURL, path+"?") {
		t.Fatal(first)
	}
	last := decodePageResponse[postResult](t, publicGet(a, first.NextURL), 200)
	if len(last.Items) != 1 || last.Items[0].ID != posts[2].ID || last.NextURL != "" {
		t.Fatal(last)
	}
	if w := publicGet(a, path+"?tag=Go"); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if _, _, err := a.publications.SetWithChanges(a.vault, "query-1.md", false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	after := decodePageResponse[postResult](t, publicGet(a, path), 200)
	if after.Total != 1 || after.Items[0].ID != posts[2].ID {
		t.Fatal(after)
	}
	if w := publicGet(a, "/api"+posts[1].URL+"/related"); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func distinctRecentQueries(start, count int) string {
	var output strings.Builder
	for i := range count {
		fmt.Fprintf(&output, `{{len (recentPosts %d)}}`, start+i)
	}
	return output.String()
}

func TestPageFragmentQueryScope(t *testing.T) {
	a, data, _ := queryFixture(t)
	root := filepath.Join(data, "themes", "feed")
	if err := os.MkdirAll(filepath.Join(root, "page-templates"), 0700); err != nil {
		t.Fatal(err)
	}
	const random = `{{range randomPosts .Options.count}}{{.ID}} {{end}}`
	for name, raw := range map[string]string{
		"theme.json":    `{"name":"Feed","version":"1","apiVersion":2,"settings":"settings.json","pageTemplates":[{"id":"sample","label":"Sample"}]}`,
		"settings.json": `{"groups":[{"id":"list","title":"List","fields":[{"id":"count","label":"Count","type":"number","default":3}]}]}`,
		"index.html":    `Home`, "post.html": `{{.Post.Title}}`,
		"page.html":                  `{{.Content}}|` + random,
		"page-templates/sample.html": random,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := testHandler(t, a)
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "feed"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	input := map[string]string{"slug": "links", "title": "Links", "source": "Page text", "template": "feed/sample"}
	preview := decodePageResponse[struct{ PreviewHTML string }](t, editRequest(h, "POST", pagesAPI+"/preview", input), 200)
	if len(publicPostIDTokens(preview.PreviewHTML)) != 6 {
		t.Fatal(preview.PreviewHTML)
	}
	page := decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, input), 201)
	for _, w := range []string{publicGet(a, page.URL).Body.String(), editRequest(h, "GET", "/admin/theme-preview/feed?path="+url.QueryEscape(page.URL), nil).Body.String()} {
		inner, outer, ok := strings.Cut(w, "|")
		if !ok || inner != outer || len(publicPostIDTokens(inner)) != 3 {
			t.Fatalf("fragment and outer template did not share one query: %s", w)
		}
	}
	// Neither piece alone exceeds the call limit. Together they must fail.
	for i, name := range []string{"page.html", "page-templates/sample.html"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(distinctRecentQueries(1+i*17, 17)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if w := editRequest(h, "GET", "/admin/theme-preview/feed?path="+url.QueryEscape(page.URL), nil); w.Code != 400 || !strings.Contains(w.Body.String(), "32") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func publicPostIDTokens(text string) []string {
	return regexp.MustCompile(`\b[0-9a-f]{32}\b`).FindAllString(text, -1)
}

func TestThemeQueryFunctionsAndPreview(t *testing.T) {
	a, data, posts := queryFixture(t)
	root := filepath.Join(data, "themes", "query")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"theme.json":   `{"name":"Queries","version":"1","apiVersion":2}`,
		"index.html":   `{{range .Posts}}{{.Title}} {{end}}{{with .Pagination.NextURL}}<a rel="next" href="{{.}}">Next</a>{{end}}`,
		"page.html":    `{{.Content}}`,
		"post.html":    `{{.Post.Title}}|{{range relatedPosts .Post.ID 3}}{{.Title}},{{end}}|{{with .PreviousPost}}{{.Title}}{{end}}|{{with .NextPost}}{{.Title}}{{end}}`,
		"archive.html": `{{ $r := queryPosts (dict "tag" "go" "orderBy" "title" "order" "asc" "limit" 2) }}{{ $r.Total }}/{{ $r.TotalPages }}:{{range $r.Items}}{{.Title}},{{end}}|{{len (recentPosts 3)}}|{{len (randomPosts 2)}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := testHandler(t, a)
	const preview = "/admin/theme-preview/query?path="
	w := editRequest(h, "GET", preview+url.QueryEscape("/?tag=go&limit=1&orderBy=title&order=asc"), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Alpha") {
		t.Fatal(w.Code, w.Body.String())
	}
	next := queryNav(t, w.Body.String(), "next")
	if !strings.HasPrefix(next, preview) {
		t.Fatal(next)
	}
	if w := editRequest(h, "GET", next, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Beta") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "query"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if got := publicGet(a, "/archives").Body.String(); got != "3/2:Alpha,Beta,|3|2" {
		t.Fatal(got)
	}
	got := strings.Split(publicGet(a, posts[0].URL).Body.String(), "|")
	if len(got) != 4 || got[1] != "Beta,Alpha," {
		t.Fatal(got)
	}
	if _, _, err := a.publications.SetWithChanges(a.vault, "query-1.md", false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := publicGet(a, posts[0].URL).Body.String(); !strings.HasPrefix(got, "Gamma|Alpha,|") || strings.Contains(got, "Beta") {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(`{{if gt .Pagination.Total 1}}`+distinctRecentQueries(1, maxTemplateQueries+1)+`{{else}}OK{{end}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "GET", preview+"/", nil); w.Code != 400 || !strings.Contains(w.Body.String(), "32") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := publicGet(a, "/"); w.Code != 200 || !strings.Contains(w.Body.String(), posts[0].URL) {
		t.Fatal("budget failure did not fall back", w.Code, w.Body.String())
	}
}

func TestTemplateQueryCacheHitsAreFree(t *testing.T) {
	a, _, _ := queryFixture(t)
	q := a.publicQuery()
	for _, raw := range []string{"limit=2", "tag=absent"} {
		f, _ := parsePostQuery(raw)
		first, err := q.templateList(f)
		if err != nil {
			t.Fatal(err)
		}
		calls, scans, rows := q.calls, q.scans, q.rows
		for range maxTemplateQueries + 1 {
			got, err := q.templateList(f)
			if err != nil || got.Total != first.Total || len(got.Items) != len(first.Items) {
				t.Fatal(got, err)
			}
		}
		if q.calls != calls || q.scans != scans || q.rows != rows {
			t.Fatal("cache hits consumed budget")
		}
	}
}

func TestQueryDictPairs(t *testing.T) {
	var pairs []any
	for i := range 13 {
		pairs = append(pairs, fmt.Sprintf("key%d", i), i)
	}
	if got, err := queryDict(pairs...); err != nil || len(got) != 13 {
		t.Fatal(got, err)
	}
	for _, bad := range [][]any{{"key"}, {"key", 1, "key", 2}, {"", 1}, {1, 2}} {
		if _, err := queryDict(bad...); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPublicQueryBudget(t *testing.T) {
	articles := map[string]*publication.Article{}
	for i := range maxQueryRows + 1 {
		id := fmt.Sprintf("%032x", i+1)
		articles[id] = &publication.Article{ID: id, Enabled: true, Title: "same", PublishedAt: time.Unix(0, 0), Source: "Public"}
	}
	q := newPublicQuery(articles, publication.DefaultBlog(), 0)
	f, _ := parsePostQuery("orderBy=title&limit=100")
	for f.Page = 1; f.Page <= 5; f.Page++ {
		got, err := q.templateList(f)
		if err != nil || got.Total != len(articles) || len(got.Items) != 100 || !slices.IsSortedFunc(got.Items, func(a, b themePost) int { return strings.Compare(a.ID, b.ID) }) {
			t.Fatal(err, got.Total)
		}
	}
	if _, err := q.templateList(f); err != errQueryRows || len(q.excerpts) != maxQueryRows {
		t.Fatal("row budget failed", err)
	}
	f.Page = 1
	if got, err := q.templateList(f); err != nil || len(got.Items) != 100 {
		t.Fatal("cached page unavailable at row limit", err)
	}
}

func TestPublicQueryScanBudget(t *testing.T) {
	// Empty results can still require full scans; hit that limit before the call limit.
	q := newPublicQuery(nil, publication.DefaultBlog(), 0)
	q.posts = make([]*publication.Article, maxQueryScans/10)
	for i := range q.posts {
		q.posts[i] = &publication.Article{ID: fmt.Sprintf("%032x", i+1)}
	}
	for i := range 10 {
		if _, err := q.templateList(postQuery{Year: 2000 + i, Page: 1, Limit: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := q.templateList(postQuery{Year: 2010, Page: 1, Limit: 1}); err == nil {
		t.Fatal("scan budget failed")
	}
}

func TestPublicQueryConcurrency(t *testing.T) {
	a, _, _ := queryFixture(t)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			path := fmt.Sprintf("/api/posts?orderBy=title&order=asc&limit=1&page=%d", 1+i%4)
			w := publicGet(a, path)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), []string{"Alpha", "Beta", "Delta", "Gamma"}[i%4]) {
				t.Errorf("%s: %s", path, w.Body.String())
			}
		})
	}
	wg.Wait()
}
