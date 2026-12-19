package web

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"obblog/internal/publication"
)

var optionalThemeViews = []string{"archive", "category", "tag", "search", "author", "404"}

func isViewFile(name string) bool {
	view := strings.TrimSuffix(name, ".html")
	return slices.Contains(themeViews, view) || slices.Contains(optionalThemeViews, view)
}

// The requested view stays visible as .View, even if a more general template
// renders it. Fallback markup preserves the selected theme’s public navigation.
func (t publicTheme) resolveView(view string) (publicTheme, string) {
	if t.info.ID != defaultPublicTheme && t.tmpl.Lookup(view+".html") != nil {
		return t, view
	}
	switch view {
	case "category", "tag", "search", "author":
		view = "archive"
		if t.info.ID != defaultPublicTheme && t.tmpl.Lookup("archive.html") != nil {
			return t, view
		}
	}
	if t.info.ID != defaultPublicTheme {
		t = builtinPublicTheme
	}
	return t, view
}

func (t publicTheme) bindNavigation(data *themeData, q *PublicQuery) {
	data.Menus = t.resolveMenus(q)
	data.PrimaryBound = q.blog.MenuBindings[t.info.ID]["primary"] != ""
}

func (q *PublicQuery) previewTargets() map[string]any {
	targets := map[string]any{"notFound": "/404", "search": postQuery{Query: "示例"}.link(archivePath, 1)}
	if q.blog.Author != "" {
		targets["author"] = "/author"
	}
	if len(q.posts) > 0 {
		targets["post"] = publication.URL(q.posts[0].ID)
		needle := []rune(q.posts[0].Title)
		targets["search"] = postQuery{Query: string(needle[:min(20, len(needle))])}.link(archivePath, 1)
	}
	for _, post := range q.posts {
		if targets["category"] == nil && len(post.Categories) > 0 {
			targets["category"] = postQuery{Category: post.Categories[0]}.link(archivePath, 1)
		}
		if targets["tag"] == nil && len(post.Tags) > 0 {
			targets["tag"] = postQuery{Tag: post.Tags[0]}.link(archivePath, 1)
		}
		if targets["category"] != nil && targets["tag"] != nil {
			break
		}
	}
	pages := make([]map[string]string, 0, len(q.blog.Pages))
	for _, page := range q.blog.Pages {
		link := publication.PageURL(page.Slug)
		if len(pages) == 0 {
			targets["page"] = link
		}
		pages = append(pages, map[string]string{"title": page.Title, "url": link})
	}
	targets["pages"] = pages
	return targets
}

func (a *App) publicView(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	a.serveView(w, r, r.URL, nil)
}

// Both authenticated preview and public HTML use this dispatcher. Never send
// a preview target through the HTTP mux or forward the session to a URL.
func (a *App) serveView(w http.ResponseWriter, r *http.Request, u *url.URL, preview *publicTheme) {
	prefix, value, split := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	switch prefix {
	case "admin", "install", "api", "theme-assets", "theme-media", "theme-preview", "theme-client.mjs", "theme-modules", "media", "site-media", "healthz":
		http.NotFound(w, r)
		return
	}
	if u.Path == "/" || u.Path == archivePath || u.Path == "/author" {
		a.renderPostList(w, r, u.Path, u.RawQuery, preview)
		return
	}
	isDetail := split && value != "" && !strings.Contains(value, "/") && (prefix == "pages" || prefix == "posts")
	if preview != nil && !isDetail && u.Path != "/404" {
		http.NotFound(w, r)
		return
	}
	if (prefix == "posts" || u.Path == "/404") && u.RawQuery != "" {
		fail(w, 400, "这个页面不接受查询参数")
		return
	}
	q := a.publicQuery()
	t := a.themeForRequest(r, q, preview)
	q.postFields = t.postFields
	if !isDetail {
		writeThemedPage(w, "404", newThemeData(q.blog), t, preview != nil, q)
		return
	}
	var data themeData
	var err error
	view := "post"
	if prefix == "posts" {
		data, err = q.postData(value)
	} else {
		view = "page"
		data, err = q.pageData(value, t)
		if err == nil {
			item, _ := t.pageTemplate(data.Page.Template)
			if err = q.populatePage(&data, item, u.RawQuery); err != nil {
				fail(w, 400, err.Error())
				return
			}
			if preview != nil {
				data.Pagination.wrapPreview(t)
			}
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		view = "404"
		data = newThemeData(q.blog)
	} else if err != nil {
		fail(w, 500, "内容渲染失败")
		return
	}
	writeThemedPage(w, view, data, t, preview != nil, q)
}

func (p *pagination) wrapPreview(t publicTheme) {
	prefix := "/admin/theme-preview/"
	if t.readerOrigin != "" {
		prefix = "/theme-preview/"
	}
	for _, link := range []*string{&p.PrevURL, &p.NextURL} {
		if *link != "" {
			*link = prefix + t.info.ID + "?path=" + url.QueryEscape(*link)
		}
	}
}
