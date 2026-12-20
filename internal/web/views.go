package web

import (
	"errors"
	"fmt"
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

// Draft and live pages render through the same layout. Preview reports a
// broken template; readers get the next available layout, never partial HTML.
func (a *App) renderView(view string, data themeData, t publicTheme, preview bool, q *PublicQuery) ([]byte, error) {
	data.View = view
	// A page fallback changes only the layout: keep the original navigation
	// and expose only slots declared by that theme and read by the fallback.
	data.widgets = a.widgetSlots(q, t.widgetAreas, preview)
	q.postFields = t.postFields
	t.bindNavigation(&data, q)
	entry := view
	for t.info.ID != defaultPublicTheme {
		body, err := a.executeLayout(t, entry, data, q)
		if err == nil {
			return t.enhance(body, view, preview), nil
		}
		if preview && !(errors.Is(err, errMissingView) && slices.Contains(optionalThemeViews, entry)) {
			return nil, err
		}
		switch entry {
		case "category", "tag", "search", "author":
			entry = "archive"
			continue
		case "page":
			if data.Page.Template != "" && data.Page.Template != friendsTemplateID {
				page := *data.Page
				page.Template = ""
				data.Page = &page
				continue
			}
		}
		t = builtinPublicTheme
		if data.Page != nil {
			page := *data.Page
			page.Fields = t.pageFields.project(nil)
			data.Page = &page
		}
	}
	if _, ok := data.Menus["primary"]; !ok {
		data.Menus["primary"] = pageLinks(q.blog.Pages)
		data.PrimaryBound = false
	}
	if data.Archive != nil {
		entry = "archive"
	}
	return a.executeLayout(t, entry, data, q)
}

func (a *App) writeThemedPage(w http.ResponseWriter, view string, data themeData, t publicTheme, preview bool, q *PublicQuery) {
	body, err := a.renderView(view, data, t, preview, q)
	if err != nil {
		if preview {
			fail(w, 400, fmt.Sprintf("主题预览失败：%v", err))
		} else {
			fail(w, 500, "页面渲染失败")
		}
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if view == "404" {
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write(body)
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
	case "admin", "install", "api", "theme-assets", "theme-media", "media", "site-media", "healthz":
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
	q := a.publicQueryWithContext(r.Context())
	t := a.themeForRequest(q, preview)
	q.postFields = t.postFields
	if !isDetail {
		a.writeThemedPage(w, "404", newThemeData(q.blog), t, preview != nil, q)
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
				data.Pagination.wrapPreview(t.info.ID)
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
	a.writeThemedPage(w, view, data, t, preview != nil, q)
}

func (p *pagination) wrapPreview(id string) {
	for _, link := range []*string{&p.PrevURL, &p.NextURL} {
		if *link != "" {
			*link = "/admin/theme-preview/" + id + "?path=" + url.QueryEscape(*link)
		}
	}
}
