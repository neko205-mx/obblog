package web

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"obblog/internal/publication"
)

func searchPublic(t *testing.T, a *App, term string) searchResult {
	t.Helper()
	return decodePageResponse[searchResult](t, publicGet(a, "/api/search?q="+url.QueryEscape(term)), 200)
}

func TestPublicSearchVisibleContent(t *testing.T) {
	a, dir, _ := publishFixture(t)
	const source = `---
title: SearchTitle
date: 2023-01-01
tags: [TagOnly]
categories: [分类专用]
secret: hiddenYAML
---

完整**公开**内容 &amp; [正文链接](https://hiddenlink.invalid/hiddenpath "hiddenattr")

![hiddenalt](https://hiddenimg.invalid/pic.png)

%% hiddencomment %%

<script>hiddenscript</script>

https://hiddenauto.invalid/path

second body`
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	first := publishForTest(t, a, "first.md", nil)
	second := publishForTest(t, a, "second.md", nil)
	h := testHandler(t, a)
	for _, slug := range []string{"z-last", "a-first"} {
		decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, map[string]string{
			"slug": slug, "title": "Standalone", "source": "---\nmeta: hiddenpage\n---\nSecond body page %% hiddenpagecomment %% [visible](https://hiddenurl.invalid/)",
		}), 201)
	}
	for _, term := range []string{"tagonly", "分类专用", "SearchTitle", "完整公开内容 & 正文链接"} {
		got := searchPublic(t, a, term)
		if got.Total != 1 || len(got.Items) != 1 || got.Items[0].URL != first.URL || got.Items[0].Type != "post" || got.Items[0].Title != "SearchTitle" || !strings.Contains(got.Items[0].Excerpt, "完整公开内容 & 正文链接") || strings.Contains(got.Items[0].Excerpt, "hidden") {
			t.Fatalf("unexpected match for %q: %+v", term, got)
		}
	}
	for _, term := range []string{"hidden", "private_body", "PRIVATE_TITLE", "first.md", "z-last", first.ID, "/admin/", "raw HTML omitted", "SearchTitle\nTagOnly"} {
		got := searchPublic(t, a, term)
		if got.Total != 0 || got.TotalPages != 0 || got.Items == nil || len(got.Items) != 0 {
			t.Fatalf("matched non-public or non-text data %q: %+v", term, got)
		}
	}
	got := searchPublic(t, a, "  SECOND body ")
	if got.Page != 1 || got.Limit != 20 || got.Total != 4 || got.TotalPages != 1 || len(got.Items) != 4 {
		t.Fatal(got)
	}
	for i, href := range []string{second.URL, first.URL, "/pages/z-last", "/pages/a-first"} {
		if got.Items[i].URL != href || strings.Contains(got.Items[i].Excerpt, "hidden") {
			t.Fatal(got.Items)
		}
	}
	page := decodePageResponse[searchResult](t, publicGet(a, "/api/search?q=second+body&page=2&limit=3"), 200)
	if page.Total != 4 || page.Page != 2 || page.Limit != 3 || page.TotalPages != 2 || len(page.Items) != 1 || page.Items[0].Type != "page" || page.Items[0].URL != "/pages/a-first" {
		t.Fatal(page)
	}
	empty := decodePageResponse[searchResult](t, publicGet(a, "/api/search?q=second+body&page=3&limit=3"), 200)
	if empty.Total != 4 || empty.Items == nil || len(empty.Items) != 0 {
		t.Fatal(empty)
	}
}

func TestPublicSearchRefreshAndWithdrawal(t *testing.T) {
	a, dir, _ := publishFixture(t)
	h := testHandler(t, a)
	publishForTest(t, a, "first.md", nil)
	check := func(term string, want int) {
		t.Helper()
		if got := searchPublic(t, a, term); got.Total != want {
			t.Fatalf("%q: got %+v, want %d", term, got, want)
		}
	}
	check("article ending", 1)
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte("# New\n\n"+strings.Repeat("汉", 300)+"NEW_BODY"), 0600); err != nil {
		t.Fatal(err)
	}
	check("NEW_BODY", 0)
	if w := editRequest(h, "POST", "/admin/api/publications/refresh", nil); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	check("article ending", 0)
	got := searchPublic(t, a, "NEW_BODY")
	if len(got.Items) != 1 || !utf8.ValidString(got.Items[0].Excerpt) || utf8.RuneCountInString(got.Items[0].Excerpt) > 141 {
		t.Fatal(got)
	}
	if w := editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": false}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	check("NEW_BODY", 0)
	p := decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, map[string]string{"slug": "info", "title": "MetadataTitle", "source": "old page"}), 201)
	check("MetadataTitle", 1)
	check("old page", 1)
	updated := decodePageResponse[pageDetail](t, editRequest(h, "PUT", pagesAPI+"/info", map[string]string{"slug": "info", "title": "NewTitle", "source": "new page", "revision": p.Revision}), 200)
	check("old page", 0)
	check("new page", 1)
	if w := editRequest(h, "DELETE", pagesAPI+"/info", map[string]string{"revision": updated.Revision}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	check("new page", 0)
}

func TestPublicSearchThemeFormatChange(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	const id = "plain-journal"
	root := filepath.Join(data, "themes", id)
	if err := os.CopyFS(root, os.DirFS("../../examples/themes/"+id)); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, map[string]string{"slug": "sites", "title": "Sites", "template": id + "/profile", "source": `[Blog](https://example.org/ "CardDescription")`}), 201)
	if got := searchPublic(t, a, "CardDescription"); got.Total != 0 {
		t.Fatal("indexed a title attribute", got)
	}
	path := filepath.Join(root, "theme.json")
	manifest, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(manifest), `"id": "profile"`, `"id": "profile", "format": "friend-links"`, 1)
	if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	if got := searchPublic(t, a, "CardDescription"); got.Total != 1 {
		t.Fatal("missed visible card description", got)
	}
	for i, theme := range []string{defaultPublicTheme, id} {
		if err := a.publications.SetPublicTheme(theme); err != nil {
			t.Fatal(err)
		}
		if got := searchPublic(t, a, "CardDescription"); got.Total != i {
			t.Fatal("stale format after theme switch", theme, got)
		}
	}
	if err := os.WriteFile(path, manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if got := searchPublic(t, a, "CardDescription"); got.Total != 0 {
		t.Fatal("stale card description", got)
	}
}

func TestPublicSearchCacheHit(t *testing.T) {
	a, _, _ := queryFixture(t)
	first, err := a.searchDocuments(t.Context())
	if err != nil || len(first) != 4 {
		t.Fatal(len(first), err)
	}
	for range 3 {
		next, err := a.searchDocuments(t.Context())
		if err != nil || len(next) != len(first) || &next[0] != &first[0] {
			t.Fatal("index not reused", err)
		}
	}
	if _, _, err := a.publications.SetWithChanges(a.vault, "query-0.md", false, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	next, err := a.searchDocuments(t.Context())
	if err != nil || len(next) != 3 || &next[0] == &first[0] {
		t.Fatal("index not refreshed", err)
	}
}

func TestPublicSearchValidationAndConcurrency(t *testing.T) {
	a, _, _ := publishFixture(t)
	if got := searchPublic(t, a, "nothing"); got.Items == nil || len(got.Items) != 0 || got.Total != 0 || got.TotalPages != 0 {
		t.Fatal("empty site must return an empty result", got)
	}
	for _, raw := range []string{"", "q=+", "q=x&q=y", "q=%FF", "q=%zz", "q=x&tag=", "q=x&year=2024", "q=x&unknown=1", "q=x&limit=0", "q=x&limit=101", "q=x&page=1000001", "q=x&page=1&page=1", "q=" + strings.Repeat("q", 513)} {
		if w := publicGet(a, "/api/search?"+raw); w.Code != 400 {
			t.Fatalf("%s: %d", raw, w.Code)
		}
	}
	publishForTest(t, a, "first.md", nil)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			w := publicGet(a, "/api/search?q=ending")
			if w.Code != 200 || !strings.Contains(w.Body.String(), "First article") {
				t.Errorf("concurrent search: %d %s", w.Code, w.Body.String())
			}
		})
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.searchDocuments(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	q := a.publicQuery()
	q.posts = make([]*publication.Article, maxSearchDocuments+1)
	if docs, err := buildSearchDocuments(t.Context(), q, searchIndexKey{}); !errors.Is(err, errSearchLimit) || docs != nil {
		t.Fatal("oversized search must not return partial data", err)
	}
}

func TestVisibleSearchText(t *testing.T) {
	got, err := visibleSearchText(`<head><title>hidden</title></head><div>foo<b>bar</b> &amp; test<br>line</div><script>hidden</script><style>hidden</style><span hidden>hidden</span><template>hidden</template><a href="https://hidden.example">label</a> <a href="https://hidden.example">https://hidden.example</a>`)
	if err != nil || got != "foobar & test line label" {
		t.Fatal(got, err)
	}
}
