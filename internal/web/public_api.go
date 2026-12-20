package web

import (
	"errors"
	"io/fs"
	"net/http"
)

func (a *App) publicAPIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/menus/{id}", a.publicMenu)
	mux.HandleFunc("GET /api/posts", a.publicListAPI)
	mux.HandleFunc("GET /api/archives", a.publicListAPI)
	mux.HandleFunc("GET /api/posts/{id}", a.publicDetailAPI)
	mux.HandleFunc("GET /api/posts/{id}/related", a.publicListAPI)
	mux.HandleFunc("GET /api/pages/{slug}", a.publicDetailAPI)
	mux.HandleFunc("GET /api/pages", a.publicPagesAPI)
	mux.HandleFunc("GET /api/categories", a.publicTermsAPI)
	mux.HandleFunc("GET /api/tags", a.publicTermsAPI)
	mux.HandleFunc("GET /api/stats", a.publicTermsAPI)
	mux.HandleFunc("GET /api/search", a.publicSearch)
}

type listMetadata struct {
	pagination
	Filters    postQuery     `json:"filters"`
	Stats      archiveStats  `json:"stats"`
	Tags       []archiveTerm `json:"tags"`
	Categories []archiveTerm `json:"categories"`
}

func (a *App) publicListAPI(w http.ResponseWriter, r *http.Request) {
	anchor := r.PathValue("id")
	var allowed []string
	if anchor != "" {
		allowed = []string{"limit", "page"}
	}
	f, err := parsePostQuery(r.URL.RawQuery, allowed...)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	q := a.publicQuery()
	if anchor != "" {
		if _, ok := q.byID[anchor]; !ok {
			fail(w, http.StatusNotFound, "未找到公开文章")
			return
		}
		f.related = anchor
	}
	q.postFields = a.publicThemeFor(q.blog.PublicTheme).postFields
	result, err := q.list(f, maxPostLimit)
	if err != nil {
		fail(w, http.StatusInternalServerError, "文章渲染失败")
		return
	}
	result.pagination = f.pagination(r.URL.Path, result.Total)
	if anchor != "" {
		respond(w, result)
		return
	}
	archive := q.archive(f)
	meta := listMetadata{result.pagination, f, archive.Stats, archive.Tags, archive.Categories}
	if r.URL.Path == "/api/archives" {
		archive.group(result)
		respond(w, struct {
			listMetadata
			Years []archiveYear `json:"years"`
		}{meta, archive.Years})
		return
	}
	respond(w, struct {
		listMetadata
		Posts []themePost `json:"posts"`
	}{meta, result.Items})
}

func (a *App) publicTermsAPI(w http.ResponseWriter, r *http.Request) {
	archive := a.publicQuery().archive(postQuery{})
	switch r.URL.Path {
	case "/api/tags":
		respond(w, map[string]any{"tags": archive.Tags})
	case "/api/categories":
		respond(w, map[string]any{"categories": archive.Categories})
	case "/api/stats":
		respond(w, archive.Stats)
	}
}

func (a *App) publicPagesAPI(w http.ResponseWriter, r *http.Request) {
	blog := a.publicBlog()
	theme := a.publicThemeFor(blog.PublicTheme)
	pages := make([]themePage, 0, len(blog.Pages))
	for _, page := range blog.Pages {
		pages = append(pages, theme.publicPage(page))
	}
	respond(w, map[string]any{"pages": pages})
}

// Return the rendered Markdown, never the surrounding theme HTML, raw page
// source, publisher metadata, or the complete template context.
func (a *App) publicDetailAPI(w http.ResponseWriter, r *http.Request) {
	q := a.publicQuery()
	var data themeData
	var err error
	if id := r.PathValue("id"); id != "" {
		q.postFields = a.publicThemeFor(q.blog.PublicTheme).postFields
		data, err = q.postData(id)
	} else {
		data, err = q.pageData(r.PathValue("slug"), a.publicThemeFor(q.blog.PublicTheme))
	}
	if errors.Is(err, fs.ErrNotExist) {
		fail(w, 404, "未找到公开内容")
		return
	}
	if err != nil {
		fail(w, 500, "内容渲染失败")
		return
	}
	response := map[string]any{"html": data.Content, "headings": data.Headings}
	if data.Post != nil {
		response["post"] = data.Post
		response["previousPost"] = data.PreviousPost
		response["nextPost"] = data.NextPost
	} else {
		response["page"] = data.Page
	}
	respond(w, response)
}
