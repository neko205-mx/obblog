package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"obblog/internal/markdown"
	"obblog/internal/publication"
	"obblog/internal/vault"
)

type publicationInfo struct {
	ID          string     `json:"id,omitempty"`
	Enabled     bool       `json:"enabled"`
	URL         string     `json:"url,omitempty"`
	PublishedAt *time.Time `json:"publishedAt,omitempty"`
	UpdatedAt   *time.Time `json:"updatedAt,omitempty"`
	Title       string     `json:"title,omitempty"`
	Tags        []string   `json:"tags,omitempty"`
	Categories  []string   `json:"categories,omitempty"`
}

func publicationStatus(article *publication.Article) publicationInfo {
	if article == nil {
		return publicationInfo{}
	}
	return publicationInfo{ID: article.ID, Enabled: article.Enabled, URL: publication.URL(article.ID),
		PublishedAt: &article.PublishedAt, UpdatedAt: &article.UpdatedAt, Title: article.Title, Tags: article.Tags, Categories: article.Categories}
}

func (a *App) publicationStatus(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	if !vault.ValidPath(name) || vault.Kind(name) != "note" {
		fail(w, 404, "笔记不存在")
		return
	}
	article := a.publications.Snapshot()[name]
	if article == nil {
		if _, _, err := a.vault.ReadNote(name); err != nil {
			fail(w, 404, "笔记不存在")
			return
		}
	}
	respond(w, publicationStatus(article))
}

type blogConfig struct {
	publication.BlogMetadata
	Accents []string `json:"accents"`
	Vault   string   `json:"vault"`
}

func (a *App) blogConfigView(metadata publication.BlogMetadata) blogConfig {
	return blogConfig{BlogMetadata: metadata, Accents: publication.Accents, Vault: a.vault.Name}
}

func (a *App) blogSettings(w http.ResponseWriter, r *http.Request) {
	respond(w, a.blogConfigView(a.publications.Metadata()))
}

func (a *App) saveBlogSettings(w http.ResponseWriter, r *http.Request) {
	var input publication.BlogMetadata
	if !decodeSettingsJSON(w, r, &input, 16<<10, "无效的博客配置") {
		return
	}
	cleaned, err := a.publications.SetBlog(input)
	switch {
	case err == nil:
		respond(w, a.blogConfigView(cleaned))
	case errors.Is(err, publication.ErrInvalidBlogMetadata):
		fail(w, http.StatusBadRequest, err.Error())
	default:
		log.Printf("save blog settings: %v", err)
		fail(w, http.StatusInternalServerError, "博客配置保存失败，请检查磁盘空间与目录权限")
	}
}

// Allow JSON to escape every byte of the maximum decoded Markdown source as
// a six-byte Unicode escape, plus space for page metadata and revision.
const maxPageRequest = 6*publication.MaxPageSource + 256<<10

func decodeSettingsJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64, invalid string) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "请使用 JSON 请求")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	err = d.Decode(dst)
	if err == nil {
		var extra any
		err = d.Decode(&extra)
		if err == io.EOF {
			return true
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "请求超过大小限制")
	} else {
		fail(w, http.StatusBadRequest, invalid)
	}
	return false
}

type pageDetail struct {
	FieldTheme string         `json:"fieldTheme"`
	Fields     map[string]any `json:"fields"`
	publication.PageSummary
	Source string `json:"source"`
}

type pageRequest struct {
	FieldTheme string         `json:"fieldTheme,omitempty"`
	Fields     map[string]any `json:"fields,omitempty"`
	Slug       string         `json:"slug"`
	Title      string         `json:"title"`
	Source     *string        `json:"source"`
	Template   string         `json:"template,omitempty"`
}

func (in pageRequest) input(w http.ResponseWriter) (publication.PageInput, bool) {
	if in.Source == nil {
		fail(w, http.StatusBadRequest, "必须提供字符串类型的正文")
		return publication.PageInput{}, false
	}
	if len(*in.Source) > publication.MaxPageSource {
		fail(w, http.StatusRequestEntityTooLarge, publication.ErrPageTooLarge.Error())
		return publication.PageInput{}, false
	}
	if !publication.ValidPageTemplate(in.Template) {
		fail(w, http.StatusBadRequest, "独立页面模板标识无效")
		return publication.PageInput{}, false
	}
	return publication.PageInput{FieldTheme: in.FieldTheme, Fields: in.Fields, Slug: in.Slug, Title: in.Title, Source: *in.Source, Template: in.Template}, true
}

func (a *App) listStandalonePages(w http.ResponseWriter, r *http.Request) {
	pages, paths := a.publications.Pages()
	sort.Strings(paths)
	type linkableNote struct {
		Path string `json:"path"`
	}
	notes := make([]linkableNote, 0, len(paths))
	for _, path := range paths {
		notes = append(notes, linkableNote{Path: path})
	}
	theme := a.effectivePublicTheme()
	respond(w, struct {
		FieldTheme    string                    `json:"fieldTheme"`
		PageFields    contentFields             `json:"pageFields"`
		Pages         []publication.PageSummary `json:"pages"`
		Limit         int                       `json:"limit"`
		LinkableNotes []linkableNote            `json:"linkableNotes"`
		Templates     []pageTemplate            `json:"templates"`
	}{theme.info.ID, theme.pageFields, pages, publication.PageLimit, notes, theme.pageTemplateCatalog()})
}

func (a *App) getStandalonePage(w http.ResponseWriter, r *http.Request) {
	page := a.publications.Page(r.PathValue("slug"))
	if page == nil {
		standaloneError(w, fs.ErrNotExist)
		return
	}
	respond(w, a.effectivePublicTheme().pageDetail(*page))
}

func (a *App) createStandalonePage(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decodeSettingsJSON(w, r, &req, maxPageRequest, "无效的独立页面请求") {
		return
	}
	input, ok := req.input(w)
	if !ok {
		return
	}
	theme := a.effectivePublicTheme()
	if !a.pageFieldsInput(w, theme, &input) {
		return
	}
	if !theme.acceptsPageTemplate(input.Template) {
		fail(w, http.StatusBadRequest, "当前主题不提供该页面模板")
		return
	}
	page, err := a.publications.CreatePage(input)
	if err != nil {
		standaloneError(w, err)
		return
	}
	w.Header().Set("Location", "/admin/api/pages/"+page.Slug)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	respond(w, theme.pageDetail(page))
}

func (a *App) updateStandalonePage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		pageRequest
		Revision string `json:"revision"`
	}
	if !decodeSettingsJSON(w, r, &req, maxPageRequest, "无效的独立页面请求") || !requirePageRevision(w, req.Revision) {
		return
	}
	input, ok := req.input(w)
	if !ok {
		return
	}
	theme := a.effectivePublicTheme()
	if !a.pageFieldsInput(w, theme, &input) {
		return
	}
	// Preserve older pages even if their template was disabled or removed.
	if previous := a.publications.Page(r.PathValue("slug")); previous != nil && previous.Template != input.Template && !theme.acceptsPageTemplate(input.Template) {
		fail(w, http.StatusBadRequest, "当前主题不提供该页面模板")
		return
	}
	page, err := a.publications.UpdatePage(r.PathValue("slug"), input, req.Revision)
	if err != nil {
		standaloneError(w, err)
		return
	}
	respond(w, theme.pageDetail(page))
}

func (a *App) deleteStandalonePage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision string `json:"revision"`
	}
	if !decodeSettingsJSON(w, r, &req, 1024, "无效的独立页面请求") || !requirePageRevision(w, req.Revision) {
		return
	}
	if err := a.publications.DeletePage(r.PathValue("slug"), req.Revision); err != nil {
		standaloneError(w, err)
		return
	}
	respond(w, map[string]bool{"ok": true})
}

func requirePageRevision(w http.ResponseWriter, revision string) bool {
	if strings.TrimSpace(revision) == "" {
		fail(w, http.StatusBadRequest, "必须提供当前页面的版本")
		return false
	}
	return true
}

func standaloneError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fail(w, http.StatusNotFound, "独立页面不存在")
	case errors.Is(err, publication.ErrInvalidPage):
		fail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, publication.ErrPageTooLarge):
		fail(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, publication.ErrPageExists), errors.Is(err, publication.ErrPageConflict), errors.Is(err, publication.ErrPageLimit):
		fail(w, http.StatusConflict, err.Error())
	default:
		log.Printf("write standalone page: %v", err)
		fail(w, http.StatusInternalServerError, "独立页面保存失败，请检查磁盘空间与目录权限")
	}
}

func (a *App) previewStandalonePage(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if !decodeSettingsJSON(w, r, &req, maxPageRequest, "无效的独立页面预览") {
		return
	}
	input, ok := req.input(w)
	if !ok {
		return
	}
	q := a.publicQuery()
	theme := a.publicThemeFor(q.blog.PublicTheme)
	if !a.pageFieldsInput(w, theme, &input) {
		return
	}
	item, found := theme.pageTemplate(input.Template)
	articles := q.articles
	rendered, err := renderStandalone(input.Source, articles, item.Format)
	if err != nil {
		fail(w, http.StatusInternalServerError, "页面渲染失败")
		return
	}
	preview := struct {
		*markdown.Result
		SandboxHTML string `json:"sandboxHTML,omitempty"`
		Warning     string `json:"templateWarning,omitempty"`
	}{Result: rendered}
	if input.Template != "" && !found {
		preview.Warning = "当前主题不提供这个模板，已使用普通 Markdown 预览。"
	} else if item.fragment != "" {
		// Metadata is still allowed to be incomplete while editing a draft.
		page := publication.BlogPage{Title: input.Title, Slug: input.Slug, Template: input.Template, ThemeFields: map[string]map[string]any{theme.info.ID: input.Fields}}
		bound, err := theme.withQuery(q)
		var fragment template.HTML
		if err == nil {
			fragment, err = bound.executePageFragment(item, theme.pageThemeData(q.blog, page, rendered))
		}
		if err == nil {
			preview.SandboxHTML = themeFragmentPreview(item, fragment)
		} else {
			preview.Warning = "页面模板预览失败，已显示安全的 Markdown 预览。"
		}
	}
	respond(w, preview)
}

// updateStatus reports whether GitHub publishes a newer build. It only checks;
// installing is deliberately a separate, explicit action.
func (a *App) updateStatus(w http.ResponseWriter, r *http.Request) {
	respond(w, a.updates.Status(r.Context()))
}

func (a *App) preferences(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		respond(w, a.publications.Preferences())
		return
	}
	var input struct {
		Values map[string]bool `json:"values"`
	}
	if !decodeSettingsJSON(w, r, &input, 64<<10, "无效的设置请求") {
		return
	}
	if input.Values == nil {
		fail(w, http.StatusBadRequest, "无效的设置请求")
		return
	}
	updated, err := a.publications.SetPreferences(input.Values)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	respond(w, updated)
}

func (a *App) setPublication(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Path        string     `json:"path"`
		Enabled     *bool      `json:"enabled"`
		PublishedAt *time.Time `json:"publishedAt"`
		Revision    string     `json:"revision"`
		GitHead     string     `json:"gitHead"`
	}
	if !decodeSettingsJSON(w, r, &input, 16<<10, "无效的发布设置") {
		return
	}
	if input.Enabled == nil {
		fail(w, 400, "无效的发布设置")
		return
	}
	if !vault.ValidPath(input.Path) || vault.Kind(input.Path) != "note" {
		fail(w, 400, "无效的笔记路径")
		return
	}
	if input.PublishedAt != nil && (input.PublishedAt.IsZero() || input.PublishedAt.Year() < 1 || input.PublishedAt.Year() > 9999 || input.PublishedAt.After(time.Now().Add(time.Minute))) {
		fail(w, 400, "无效的发布时间，不能晚于当前时间")
		return
	}
	previous := a.publications.Snapshot()[input.Path]
	var head string
	if *input.Enabled && (previous == nil || !previous.Enabled) && a.git != nil {
		var ok bool
		head, ok = a.publicationCurrent(w, r)
		if !ok {
			return
		}
		if input.GitHead != head {
			fail(w, 409, "仓库已变化，请重新读取后发布")
			return
		}
	}
	article, err := a.publications.Set(a.vault, input.Path, *input.Enabled, input.PublishedAt, head, input.Revision)
	if err != nil {
		if failPublicMetadata(w, err) {
			return
		}
		if errors.Is(err, vault.ErrConflict) {
			fail(w, 409, "笔记已变化，请重新读取后发布")
			return
		}
		if errors.Is(err, fs.ErrNotExist) {
			fail(w, 404, "笔记不存在")
			return
		}
		log.Printf("set publication: %v", err)
		fail(w, 500, "发布设置保存失败，请检查磁盘空间与目录权限")
		return
	}
	respond(w, publicationStatus(article))
}

func (a *App) publicationCurrent(w http.ResponseWriter, r *http.Request) (string, bool) {
	if a.git == nil {
		return "", true
	}
	status := a.git.Status(r.Context())
	if !status.CanWrite {
		fail(w, 409, status.Message)
		return "", false
	}
	return status.Head, true
}

func (a *App) refreshPublications(w http.ResponseWriter, r *http.Request) {
	head, ok := a.publicationCurrent(w, r)
	if !ok {
		return
	}
	if err := a.updatePublications(r.Context(), head, nil); err != nil {
		if failPublicMetadata(w, err) {
			return
		}
		log.Printf("refresh publications: %v", err)
		fail(w, 500, "公开副本更新失败，请检查磁盘空间与目录权限")
		return
	}
	respond(w, map[string]bool{"ok": true})
}

func (a *App) updatePublications(ctx context.Context, head string, saved *vault.SavedNote) error {
	var renames map[string]string
	if a.git != nil {
		if head == "" || a.git.Head(ctx) != head {
			return vault.ErrConflict
		}
		before := a.publications.Head()
		if before != "" {
			var err error
			renames, err = a.git.Renames(ctx, before, head)
			if err != nil {
				return err
			}
		}
	}
	return a.publications.Refresh(a.vault, renames, head, saved)
}

// themeRoutes serves the shared palette used by every page. It is public
// because the login and installer screens need it before a session exists.
func (a *App) themeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /theme.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Write(themeStylesheet(a.publicBlog()))
	})
}

func (a *App) publicRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", a.publicIndex)
	mux.HandleFunc("GET /posts/{id}", a.publicPost)
	mux.HandleFunc("GET "+archivePath, a.publicArchive)
	a.publicAPIRoutes(mux)
	mux.HandleFunc("GET /pages/{slug}", a.publicStandalone)
	mux.HandleFunc("GET /site-media/{blob}", a.publicSiteMedia)
	mux.HandleFunc("GET /media/{id}/{blob}", a.publicAsset)
	mux.HandleFunc("GET /blog.css", func(w http.ResponseWriter, r *http.Request) { a.static(w, r, "blog.css") })
	mux.HandleFunc("GET /archive.css", func(w http.ResponseWriter, r *http.Request) { a.static(w, r, "archive.css") })
	mux.HandleFunc("GET /page-templates.css", func(w http.ResponseWriter, r *http.Request) { a.static(w, r, "page-templates.css") })
	mux.HandleFunc("GET /theme-assets/{id}/{file...}", a.serveThemeAsset)
	// Liveness probe for the container runtime. It touches the store so a
	// wedged process, not just a closed listener, gets reported.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if a.publications == nil {
			fail(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok"))
	})
}

func (a *App) publicIndex(w http.ResponseWriter, r *http.Request) {
	a.renderPostList(w, "/", r.URL.RawQuery, nil)
}

func (a *App) publicBlog() *publication.Blog {
	if a.publications == nil {
		return publication.DefaultBlog()
	}
	return a.publications.Blog()
}

func (a *App) publicPost(w http.ResponseWriter, r *http.Request) {
	a.renderPublicPost(w, r.PathValue("id"), nil)
}

func (a *App) renderPublicPost(w http.ResponseWriter, id string, preview *publicTheme) {
	q := a.publicQuery()
	theme := a.themeForRequest(q, preview)
	q.postFields = theme.postFields
	data, err := q.postData(id)
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "404 page not found", 404)
		return
	}
	if err != nil {
		fail(w, 500, "文章渲染失败")
		return
	}
	writeThemedPage(w, "post", data, theme, preview != nil, q)
}

func (q *PublicQuery) postData(id string) (themeData, error) {
	i, ok := q.byID[id]
	if !ok {
		return themeData{}, fs.ErrNotExist
	}
	article := q.posts[i]
	rendered, err := publication.Render(article, q.articles)
	if err != nil {
		return themeData{}, err
	}
	body, titleID := rendered.HTML, ""
	if len(rendered.Headings) > 0 && rendered.Headings[0].Level == 1 && rendered.Headings[0].Text == article.Title && strings.HasPrefix(body, "<h1 ") {
		if end := strings.Index(body, "</h1>\n"); end >= 0 {
			body = body[end+len("</h1>\n"):]
			titleID = rendered.Headings[0].ID
		}
	}
	data := newThemeData(q.blog)
	post := q.postFields.summary(article, rendered)
	post.TitleID = titleID
	data.Post, data.Content, data.Headings = &post, template.HTML(body), rendered.Headings
	q.excerpts[id] = post.Excerpt
	data.PreviousPost, data.NextPost = q.adjacent(id)
	return data, nil
}

// publicStandalone renders a page that lives with the blog configuration rather
// than in the vault. Links resolve against currently published articles only.
// publishedNotes indexes enabled articles by vault-relative path.
func publishedNotes(articles map[string]*publication.Article) map[string]*vault.Entry {
	entries := make(map[string]*vault.Entry, len(articles))
	for name, article := range articles {
		if !article.Enabled || vault.Kind(name) != "note" {
			continue
		}
		entries[name] = &vault.Entry{Name: path.Base(name), Path: name, Kind: "note"}
	}
	return entries
}

// resolvePublished follows the same preference order as vault.Snapshot.resolve:
// exact path, then an implicit .md, then an unambiguous path suffix.
func resolvePublished(entries map[string]*vault.Entry, target string) *vault.Entry {
	if target == "" || strings.Contains(target, "\\") || strings.HasPrefix(target, "/") {
		return nil
	}
	target = path.Clean(target)
	candidates := []string{target}
	if vault.Kind(target) != "note" {
		candidates = append(candidates, target+".md")
	}
	for _, candidate := range candidates {
		if entry := entries[candidate]; entry != nil {
			return entry
		}
	}
	var found *vault.Entry
	for _, candidate := range candidates {
		for name, entry := range entries {
			if strings.HasSuffix(name, "/"+candidate) {
				if found != nil && found.Path != entry.Path {
					return nil // Ambiguous: report as unresolved instead of guessing.
				}
				found = entry
			}
		}
	}
	return found
}

// Safe-mode Markdown emits image src first and quotes/escapes the value. Permit
// only explicit HTTPS images, linked directly by the browser. No vault file,
// local URL, protocol-relative URL, or data URL is used as an image source.
var standaloneImageSource = regexp.MustCompile(`<img src="([^"]*)"`)

func renderStandalone(source string, articles map[string]*publication.Article, format string) (*markdown.Result, error) {
	published := publishedNotes(articles)
	rendered, err := markdown.RenderWithOptions([]byte(source), "page/standalone.md", nil, markdown.RenderOptions{
		FriendLinks: format == friendLinksFormat,
		Resolve: func(from, target string, wiki bool) (*vault.Entry, error) {
			// A standalone page lives outside the vault, so a wiki link without
			// an extension must still find the article it names.
			if entry := resolvePublished(published, target); entry != nil {
				return entry, nil
			}
			return nil, fs.ErrNotExist
		},
		NoteURL: func(name, fragment string) string {
			target := articles[name]
			if target == nil || !target.Enabled {
				return ""
			}
			href := publication.URL(target.ID)
			if fragment != "" {
				return href + "#" + url.PathEscape(markdown.Slug(fragment))
			}
			return href
		},
		AssetURL: func(name string) string { return "" },
	})
	if err != nil {
		return nil, err
	}
	rendered.HTML = standaloneImageSource.ReplaceAllStringFunc(rendered.HTML, func(tag string) string {
		value := html.UnescapeString(tag[len(`<img src="`) : len(tag)-1])
		// Match what browsers interpret; Go's URL parser and browsers disagree
		// about backslashes and unescaped control characters.
		if strings.ContainsAny(value, "\\\r\n\t") {
			return "<img"
		}
		u, err := url.Parse(value)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return "<img"
		}
		return tag
	})
	return rendered, nil
}

func (a *App) publicStandalone(w http.ResponseWriter, r *http.Request) {
	a.renderPublicStandalone(w, r.PathValue("slug"), nil)
}

func (a *App) renderPublicStandalone(w http.ResponseWriter, slug string, preview *publicTheme) {
	q := a.publicQuery()
	theme := a.themeForRequest(q, preview)
	data, err := q.pageData(slug, theme)
	if errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "404 page not found", 404)
		return
	}
	if err != nil {
		fail(w, 500, "页面渲染失败")
		return
	}
	writeThemedPage(w, "page", data, theme, preview != nil, q)
}

func (q *PublicQuery) pageData(slug string, theme publicTheme) (themeData, error) {
	for _, page := range q.blog.Pages {
		if page.Slug != slug {
			continue
		}
		item, _ := theme.pageTemplate(page.Template)
		rendered, err := renderStandalone(page.Source, q.articles, item.Format)
		if err != nil {
			return themeData{}, err
		}
		return theme.pageThemeData(q.blog, *page, rendered), nil
	}
	return themeData{}, fs.ErrNotExist
}

func (a *App) publicAsset(w http.ResponseWriter, r *http.Request) {
	if a.publications == nil {
		http.NotFound(w, r)
		return
	}
	f, name, err := a.publications.OpenAsset(r.PathValue("id"), r.PathValue("blob"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime.TypeByExtension(strings.ToLower(path.Ext(name))))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename*=UTF-8''%s", encodeFilename(name)))
	http.ServeContent(w, r, name, info.ModTime(), f)
}
