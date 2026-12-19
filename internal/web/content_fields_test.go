package web

import (
	"bytes"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/publication"
)

func bitmapFixture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func uploadSiteFixture(t *testing.T, h http.Handler, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	file, err := form.CreateFormFile("file", "private-filename.png")
	if err != nil {
		t.Fatal(err)
	}
	file.Write(data)
	form.Close()
	r := httptest.NewRequest("POST", "/admin/api/site-media", &b)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSiteMediaAndArticleCover(t *testing.T) {
	a, dir, data := publishFixture(t)
	h := testHandler(t, a)
	image := bitmapFixture(t)
	const endpoint = "/admin/api/site-media"
	if publicGet(a, endpoint).Code != 401 || uploadSiteFixture(t, a.Handler(), image).Code != 401 {
		t.Fatal("unprotected site images")
	}
	for _, bad := range [][]byte{[]byte("not an image"), []byte("GIF89afake"), uploadFixture} {
		if w := uploadSiteFixture(t, h, bad); w.Code != 415 {
			t.Fatal(w.Code)
		}
	}
	item := decodePageResponse[publication.SiteImage](t, uploadSiteFixture(t, h, image), 201)
	if !publication.ValidSiteMediaURL(item.URL) || item.Size != int64(len(image)) {
		t.Fatal(item)
	}
	if second := decodePageResponse[publication.SiteImage](t, uploadSiteFixture(t, h, image), 201); second != item {
		t.Fatal(second)
	}
	if got := decodePageResponse[struct{ Items []publication.SiteImage }](t, editRequest(h, "GET", endpoint, nil), 200); len(got.Items) != 1 || got.Items[0] != item {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(dir, "private-filename.png")); !os.IsNotExist(err) {
		t.Fatal("site upload changed vault")
	}
	state := readThemeSettings(t, h, "default")
	state.Values["logo"] = item.URL
	if w := editRequest(h, "PUT", "/admin/api/themes/default/settings", map[string]any{"revision": state.Revision, "values": state.Values}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	const source = `---
publicFields:
  summary: Manual summary
  sticky: true
  format: image
  series: Special series
  cover: {publishAttachment: private-filename.png}
  undeclared: NOT_DECLARED
series: PRIVATE_PROPERTY
cover: '[[hidden.svg]]'
date: 2020-01-01
---
# Cover story

Body excerpt.`
	if err := os.WriteFile(filepath.Join(dir, "private-filename.png"), image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	first := publishForTest(t, a, "first.md", nil)
	second := publishForTest(t, a, "second.md", nil)
	cover := a.publications.Snapshot()["first.md"].PublicCoverURL()
	for _, href := range []string{cover, item.URL} {
		w := publicGet(a, href)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), image) || strings.Contains(w.Header().Get("Content-Disposition"), "private-filename") || w.Header().Get("Content-Type") != "image/png" {
			t.Fatal(href, w.Code, w.Header())
		}
	}
	if !strings.Contains(publicGet(a, "/").Body.String(), item.URL) {
		t.Fatal("site logo missing")
	}
	for _, id := range []string{"default", "paper-notes", "plain-journal"} {
		if id != "default" {
			if err := os.CopyFS(filepath.Join(data, "themes", id), os.DirFS("../../examples/themes/"+id)); err != nil {
				t.Fatal(err)
			}
		}
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		for _, href := range []string{"/", first.URL, "/api/posts", "/api/archives", "/api" + first.URL} {
			w := publicGet(a, href)
			text := w.Body.String()
			if w.Code != 200 || !strings.Contains(text, cover) || strings.Contains(text, "PRIVATE_PROPERTY") || strings.Contains(text, "private-filename") || strings.Contains(text, "NOT_DECLARED") || strings.Contains(text, "Special series") != (id != "default") {
				t.Fatalf("%s %s: %s", id, href, text)
			}
		}
		results := decodePageResponse[postResult](t, publicGet(a, "/api/posts"), 200)
		if len(results.Items) != 2 || results.Items[0].ID != first.ID || !results.Items[0].Sticky || results.Items[0].Format != "image" || results.Items[0].Excerpt != "Manual summary" || results.Items[1].ID != second.ID {
			t.Fatal(results)
		}
	}
	if got := decodePageResponse[postResult](t, publicGet(a, "/api/posts?format=image&hasCover=true"), 200); got.Total != 1 || got.Items[0].ID != first.ID {
		t.Fatal(got)
	}
	if got := searchPublic(t, a, "Manual summary"); got.Total != 1 || got.Items[0].Excerpt != "Manual summary" {
		t.Fatal(got)
	}
	for _, term := range []string{"private-filename", "NOT_DECLARED", "PRIVATE_PROPERTY"} {
		if got := searchPublic(t, a, term); got.Total != 0 {
			t.Fatal(got)
		}
	}
	if publicGet(a, "/api/posts?hasCover=yes").Code != 400 || publicGet(a, "/api/posts?format=unknown").Code != 400 {
		t.Fatal("invalid filter accepted")
	}
	if w := editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": false}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if publicGet(a, cover).Code != 404 || publicGet(a, item.URL).Code != 200 {
		t.Fatal("media visibility not isolated")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "first.md")); err != nil || string(raw) != source {
		t.Fatal("theme switch rewrote note")
	}
}

func TestPageContentFields(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	const id = "plain-journal"
	if err := os.CopyFS(filepath.Join(data, "themes", id), os.DirFS("../../examples/themes/"+id)); err != nil {
		t.Fatal(err)
	}
	activate := func(theme string) {
		t.Helper()
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": theme}); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	activate(id)
	catalog := decodePageResponse[struct {
		FieldTheme string
		PageFields contentFields
	}](t, editRequest(h, "GET", pagesAPI, nil), 200)
	if catalog.FieldTheme != id || len(catalog.PageFields) == 0 {
		t.Fatal(catalog)
	}
	media := decodePageResponse[publication.SiteImage](t, uploadSiteFixture(t, h, bitmapFixture(t)), 201)
	fields := map[string]any{"subtitle": "Journal subtitle", "bio": "<b>Profile</b>", "banner": media.URL}
	input := map[string]any{"slug": "about", "title": "About", "source": "Content", "template": "plain-journal/profile", "fieldTheme": id, "fields": fields}
	preview := decodePageResponse[struct{ SandboxHTML string }](t, editRequest(h, "POST", pagesAPI+"/preview", input), 200)
	if !strings.Contains(preview.SandboxHTML, "&lt;b&gt;Profile&lt;/b&gt;") || publicGet(a, "/pages/about").Code != 404 {
		t.Fatal(preview)
	}
	created := decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, input), 201)
	if created.Fields["bio"] != fields["bio"] {
		t.Fatal(created)
	}
	input["revision"] = created.Revision
	for _, bad := range []map[string]any{{"bad": true}, {"bio": false}, {"banner": "/admin/api/asset"}, {"banner": "/site-media/" + strings.Repeat("0", 64) + ".png"}} {
		input["fields"] = bad
		if w := editRequest(h, "PUT", pagesAPI+"/about", input); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	input["fields"] = fields
	activate("default")
	if w := editRequest(h, "PUT", pagesAPI+"/about", input); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	input["fieldTheme"] = "default"
	input["fields"] = map[string]any{"subtitle": "Default subtitle"}
	updated := decodePageResponse[pageDetail](t, editRequest(h, "PUT", pagesAPI+"/about", input), 200)
	if updated.Revision == created.Revision || updated.Fields["subtitle"] != "Default subtitle" {
		t.Fatal(updated)
	}
	if body := publicGet(a, "/pages/about").Body.String(); !strings.Contains(body, "Default subtitle") || strings.Contains(body, "Journal subtitle") {
		t.Fatal(body)
	}
	activate(id)
	reopened := reopenRuntime(t, data).app
	for _, href := range []string{"/pages/about", "/api/pages/about", "/api/pages"} {
		body := publicGet(reopened, href).Body.String()
		if !strings.Contains(body, "Journal subtitle") || !strings.Contains(body, media.URL) || strings.Contains(body, "Default subtitle") {
			t.Fatal(href, body)
		}
	}
}
