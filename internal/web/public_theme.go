package web

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"obblog/internal/markdown"
	"obblog/internal/publication"
)

const defaultPublicTheme = "default"

// An installed theme is trusted local HTML, not trusted application code.
// In particular it must never execute script with the administrator's origin.
const externalThemeCSP = "default-src 'none'; script-src 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; media-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox"

var publicThemeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var themeAssetPath = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_./-]{0,255}$`)
var themeAssetTypes = map[string]string{
	".css": "text/css; charset=utf-8", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
}

var themeViews = []string{"index", "post", "page"}

const themeAPIVersion = 2

type themeManifest struct {
	Resources     []themeResource    `json:"resources"`
	PublicOptions []string           `json:"publicOptions"`
	Menus         []menuLocation     `json:"menus"`
	PostFields    contentFields      `json:"postFields"`
	PageFields    contentFields      `json:"pageFields"`
	Name          string             `json:"name"`
	Version       string             `json:"version"`
	Description   string             `json:"description"`
	APIVersion    int                `json:"apiVersion"`
	Settings      *string            `json:"settings"`
	PageTemplates []pageTemplateSpec `json:"pageTemplates"`
}

type publicThemeInfo struct {
	Modules        []string `json:"modules,omitempty"`
	ScriptRevision string   `json:"scriptRevision,omitempty"`
	ScriptsEnabled bool     `json:"scriptsEnabled"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Description    string   `json:"description"`
	HasSettings    bool     `json:"hasSettings"`
	Error          string   `json:"error,omitempty"`
}

type publicTheme struct {
	bundle                 themeBundle
	readerOrigin           string
	menus                  []menuLocation
	postFields, pageFields contentFields
	info                   publicThemeInfo
	tmpl                   *template.Template
	pageTemplates          []pageTemplate
	schema                 themeSettingsSchema
	// Request-local binding. Only options crosses the public template boundary.
	values, options map[string]any
	storeRevision   string
}

// Only these values cross the template boundary. Never embed publication or
// vault records here: they hold source paths, private references and raw data.
type themeLink struct{ Title, URL string }
type themeSite struct {
	Title, Description, Author, Footer, Mode, Accent string
	Navigation                                       []themeLink
	ArchiveURL                                       string
}
type themePost struct {
	CoverURL    string         `json:"coverURL"`
	Sticky      bool           `json:"sticky"`
	Format      string         `json:"format"`
	Fields      map[string]any `json:"fields"`
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	URL         string         `json:"url"`
	Excerpt     string         `json:"excerpt,omitempty"`
	TitleID     string         `json:"-"`
	DateShort   string         `json:"dateShort"`
	PublishedAt time.Time      `json:"publishedAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
	ShowUpdated bool           `json:"-"`
	Words       int            `json:"words"`
	Tags        []archiveTerm  `json:"tags"`
	Categories  []archiveTerm  `json:"categories"`
}
type themePage struct {
	Fields    map[string]any `json:"fields"`
	Title     string         `json:"title"`
	URL       string         `json:"url"`
	Template  string         `json:"-"`
	UpdatedAt time.Time      `json:"updatedAt"`
}
type themeData struct {
	Media                  map[string]string
	Isolated               bool
	View                   string
	Menus                  map[string][]themeMenuItem
	PrimaryBound           bool
	PageStyles             template.HTML
	Pagination             pagination
	PreviousPost, NextPost *themePost
	Options                map[string]any
	Site                   themeSite
	Posts                  []themePost
	Post                   *themePost
	Page                   *themePage
	Content                template.HTML
	Headings               []markdown.Heading
	FriendLinks            []markdown.FriendLink
	ThemeAttr              template.HTMLAttr
	Archive                *archiveData
}

func newThemeData(blog *publication.Blog) themeData {
	if blog == nil {
		blog = publication.DefaultBlog()
	}
	data := themeData{Site: themeSite{
		Title: blog.Title, Description: blog.Description, Author: blog.Author,
		Footer: blog.Footer, Mode: blog.Theme, Accent: blog.Accent,
		ArchiveURL: archivePath,
	}}
	for _, page := range blog.Pages {
		data.Site.Navigation = append(data.Site.Navigation, themeLink{page.Title, publication.PageURL(page.Slug)})
	}
	if blog.Theme == "light" || blog.Theme == "dark" {
		data.ThemeAttr = template.HTMLAttr(` data-theme="` + blog.Theme + `"`)
	}
	return data
}

func themeFunctions(id string) template.FuncMap {
	return template.FuncMap{
		"date":    func(t time.Time) string { return t.In(blogTimeZone).Format("2006-01-02") },
		"month":   func(t time.Time) string { return t.In(blogTimeZone).Format("2006-01") },
		"isoDate": func(t time.Time) string { return t.Format(time.RFC3339) },
		"asset": func(name string) (string, error) {
			if themeAssetType(name) == "" {
				return "", errors.New("无效的主题资源路径")
			}
			return "/theme-assets/" + id + "/" + name, nil
		},
	}
}

// Keep the built-in defaults immutable for error recovery, including when the
// selected theme's own persisted settings cannot be loaded.
var builtinPublicTheme = func() publicTheme {
	raw, err := assets.ReadFile("static/default-theme.json")
	if err != nil {
		panic(err)
	}
	schema, err := parseThemeSettingsSchema(nil, raw)
	if err != nil {
		panic(err)
	}
	t := publicTheme{
		menus:  []menuLocation{{ID: "primary", Label: "顶部导航"}, {ID: "footer", Label: "页脚导航"}},
		info:   publicThemeInfo{ID: defaultPublicTheme, Name: "OB Journal", Version: "2", Description: "内置默认主题", HasSettings: true},
		tmpl:   template.Must(template.New("public").Funcs(themeFunctions(defaultPublicTheme)).Option("missingkey=error").ParseFS(assets, "static/public.html")),
		schema: schema,
		pageFields: contentFields{
			{ID: "subtitle", Label: "副标题", Type: "text", Default: ""},
			{ID: "banner", Label: "页面横幅", Type: "image", Default: ""},
		},
	}
	if err := t.pageFields.validate(false); err != nil {
		panic(err)
	}
	t.values, t.options, err = schema.resolve(nil, defaultPublicTheme, nil)
	if err != nil {
		panic(err)
	}
	return t
}()

func (a *App) themeDirectory() string { return filepath.Join(a.dataDir, "themes") }

func (a *App) openTheme(id string) (*os.Root, error) {
	if !publicThemeID.MatchString(id) || id == defaultPublicTheme {
		return nil, fs.ErrNotExist
	}
	root, err := os.OpenRoot(a.themeDirectory())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openThemeDir(root, id)
}

func openThemeDir(root *os.Root, name string) (*os.Root, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrNotExist
	}
	return root.OpenRoot(name)
}

func openThemeFile(root *os.Root, name string) (*os.File, error) {
	// Check every component for symlinks. os.Root also confines opens if a
	// local author edits the directory while a request is in progress.
	parts := strings.Split(name, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() || i < len(parts)-1 && !info.IsDir() {
			return nil, fs.ErrNotExist
		}
	}
	return root.Open(name)
}

func readThemeFile(root *os.Root, name string, limit int64) ([]byte, error) {
	file, err := openThemeFile(root, name)
	if err != nil {
		return nil, fmt.Errorf("无法读取 %s", name)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("无法读取 %s 或文件过大", name)
	}
	return data, nil
}

func (a *App) loadPublicTheme(id string) (publicTheme, error) {
	if id == defaultPublicTheme {
		return a.bindThemeSettings(builtinPublicTheme, nil)
	}
	theme := publicTheme{info: publicThemeInfo{ID: id, Name: id}}
	root, err := a.openTheme(id)
	if err != nil {
		return theme, errors.New("主题目录不存在或无法读取")
	}
	defer root.Close()
	data, err := readThemeFile(root, "theme.json", 16<<10)
	if err != nil {
		return theme, err
	}
	var manifest themeManifest
	if err := decodeThemeJSON(data, &manifest); err != nil {
		return theme, fmt.Errorf("theme.json: %w", err)
	}
	if strings.TrimSpace(manifest.Name) == "" || len(manifest.Name) > 160 || strings.TrimSpace(manifest.Version) == "" || len(manifest.Version) > 40 || len(manifest.Description) > 1000 {
		return theme, errors.New("theme.json 缺少有效的主题名称或版本")
	}
	theme.info = publicThemeInfo{ID: id, Name: manifest.Name, Version: manifest.Version, Description: manifest.Description}
	if manifest.APIVersion != themeAPIVersion {
		return theme, fmt.Errorf("不支持的主题模板接口版本 %d，仅接受版本 %d", manifest.APIVersion, themeAPIVersion)
	}
	theme.menus = manifest.Menus
	if err := validateMenuLocations(theme.menus); err != nil {
		return theme, err
	}
	theme.postFields, theme.pageFields = manifest.PostFields, manifest.PageFields
	if err := theme.postFields.validate(true); err != nil {
		return theme, err
	}
	if err := theme.pageFields.validate(false); err != nil {
		return theme, err
	}
	if manifest.Settings != nil {
		theme.schema, err = loadThemeSettingsSchema(root, *manifest.Settings)
		if err != nil {
			return theme, err
		}
		theme.info.HasSettings = len(theme.schema.Groups) > 0
	}
	// Parsing needs function signatures only. Actual queries are bound to a
	// clone at execution time, never to this prototype.
	tmpl := template.New("public").Funcs(themeFunctions(id)).Funcs(queryFunctions(nil)).Option("missingkey=error")
	parse := func(name string) error {
		raw, err := readThemeFile(root, name, 128<<10)
		if err != nil {
			return err
		}
		_, err = tmpl.New(path.Base(name)).Parse(string(raw))
		return err
	}
	partials, err := openThemeDir(root, "partials")
	if err == nil {
		dir, err := partials.Open(".")
		if err != nil {
			partials.Close()
			return theme, errors.New("无法读取 partials")
		}
		entries, err := dir.ReadDir(33)
		dir.Close()
		partials.Close()
		if err != nil && err != io.EOF || len(entries) > 32 {
			return theme, errors.New("partials 最多可有 32 个文件")
		}
		for _, entry := range entries {
			name := entry.Name()
			if path.Ext(name) != ".html" {
				continue
			}
			if isViewFile(name) {
				return theme, errors.New("partials 不可使用入口模板的文件名")
			}
			if err := parse("partials/" + name); err != nil {
				return theme, err
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return theme, errors.New("无法读取 partials")
	}
	for _, view := range themeViews {
		if err := parse(view + ".html"); err != nil {
			return theme, err
		}
	}
	for _, view := range optionalThemeViews {
		name := view + ".html"
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return theme, fmt.Errorf("无法读取 %s", name)
		}
		if err := parse(name); err != nil {
			return theme, err
		}
	}
	theme.pageTemplates, err = loadPageTemplates(root, id, manifest.PageTemplates, theme.pageFields, tmpl)
	if err != nil {
		return theme, err
	}
	theme.tmpl = tmpl
	theme, err = a.bindThemeSettings(theme, root)
	if err == nil {
		err = a.loadBundle(root, &theme, manifest, data)
	}
	return theme, err
}

// Never execute the external theme's parsed prototype. Both validation and
// rendering get their own clone, with the same query shared by all fragments.
func (t publicTheme) withQuery(q *PublicQuery) (publicTheme, error) {
	q.postFields = t.postFields
	if t.info.ID == defaultPublicTheme {
		return t, nil
	}
	clone, err := t.tmpl.Clone()
	if err != nil {
		return t, err
	}
	t.tmpl = clone.Option("missingkey=error").Funcs(queryFunctions(q))
	return t, nil
}

func (t publicTheme) execute(view string, data themeData) ([]byte, error) {
	data.Options = t.options
	data.Media = t.mediaFor(data.View)
	var out bytes.Buffer
	name := view
	if t.info.ID != defaultPublicTheme {
		name += ".html"
	}
	if view == "page" && data.Page != nil {
		if item, ok := t.pageTemplate(data.Page.Template); ok {
			if item.Layout == "full" {
				data.PageStyles = templateStyleLinks(item)
				name = item.entry
			} else {
				if item.entry != "" {
					fragment, err := t.executePageFragment(item, data)
					if err != nil {
						return nil, err
					}
					data.Content = fragment
				}
				// Fragments do not own the surrounding document head.
				data.Content = templateStyleLinks(item) + data.Content
			}
		}
	}
	if err := t.tmpl.ExecuteTemplate(&out, name, data); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(out.Bytes())) == 0 {
		return nil, errors.New("主题输出为空")
	}
	return out.Bytes(), nil
}

func (t publicTheme) validate() error {
	data := themeData{
		Site:    themeSite{Title: "示例博客", Navigation: []themeLink{{"示例页面", "/pages/example"}}},
		Content: template.HTML("<p>示例正文</p>"), Headings: []markdown.Heading{{ID: "example", Text: "示例章节", Level: 2}},
	}
	stamp := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	article := &publication.Article{ID: strings.Repeat("1", 32), Path: "example.md", Title: "示例文章", Source: "示例正文", Enabled: true, PublishedAt: stamp, UpdatedAt: stamp, Revised: true}
	post := t.postFields.summary(article, nil)
	data.Pagination = pagination{Page: 1, Limit: defaultPostLimit, Total: 1, TotalPages: 1}
	trial := func(view string, fixture themeData) error {
		q := newPublicQuery(map[string]*publication.Article{article.Path: article}, publication.DefaultBlog(), 0)
		fixture.View = view
		t.bindNavigation(&fixture, q)
		bound, err := t.withQuery(q)
		if err != nil {
			return err
		}
		_, err = bound.execute(view, fixture)
		return err
	}
	page := themePage{Fields: t.pageFields.project(nil), Title: "示例页面", URL: "/pages/example", UpdatedAt: stamp}
	for _, view := range themeViews {
		fixture := data
		switch view {
		case "index":
			fixture.Posts = []themePost{post}
		case "post":
			fixture.Post = &post
		case "page":
			fixture.Page = &page
		}
		if err := trial(view, fixture); err != nil {
			return fmt.Errorf("%s.html: %w", view, err)
		}
	}
	for _, item := range t.pageTemplates {
		fixture := data
		page := page
		page.Template = item.ID
		page.Fields = t.fieldsFor(item.ID).project(nil)
		fixture.Posts = []themePost{post}
		fixture.Page = &page
		fixture.FriendLinks = []markdown.FriendLink{{Title: "示例博客", URL: "https://example.com/", Description: "示例简介", Initial: "示"}}
		if err := trial("page", fixture); err != nil {
			return fmt.Errorf("页面模板 %s: %w", item.ID, err)
		}
	}
	for _, view := range optionalThemeViews {
		if t.tmpl.Lookup(view+".html") == nil {
			continue
		}
		fixture := data
		if view != "404" {
			fixture.Posts = []themePost{post}
			fixture.Archive = &archiveData{Title: "归档", Years: []archiveYear{{Year: "2024", Open: true, Posts: fixture.Posts}}, Matches: 1, Stats: archiveStats{Posts: 1}}
			switch view {
			case "tag":
				fixture.Archive.Tag = "示例标签"
			case "category":
				fixture.Archive.Category = "示例分类"
			case "search":
				fixture.Archive.Query = "示例"
			case "author":
				fixture.Site.Author = "示例作者"
			}
		}
		if err := trial(view, fixture); err != nil {
			return fmt.Errorf("%s.html: %w", view, err)
		}
	}
	return nil
}

func validAssetPath(name string) bool {
	if !fs.ValidPath(name) || !themeAssetPath.MatchString(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}
func themeAssetType(name string) string {
	if !validAssetPath(name) {
		return ""
	}
	return themeAssetTypes[strings.ToLower(path.Ext(name))]
}

func (a *App) serveThemeAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	typ := themeAssetType(name)
	if typ == "" {
		http.NotFound(w, r)
		return
	}
	root, err := a.openTheme(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	assetRoot, err := openThemeDir(root, "assets")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer assetRoot.Close()
	file, err := openThemeFile(assetRoot, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if strings.HasPrefix(typ, "font/") {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func (a *App) themeStatus(w http.ResponseWriter, r *http.Request) {
	active := a.publications.PublicTheme()
	effective := defaultPublicTheme
	builtin, err := a.loadPublicTheme(defaultPublicTheme)
	if err != nil {
		builtin.info.Error = err.Error()
	}
	list := []publicThemeInfo{builtin.info}
	entries, err := os.ReadDir(a.themeDirectory())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fail(w, 500, "无法读取博客主题目录")
		return
	}
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || id == defaultPublicTheme || !publicThemeID.MatchString(id) {
			continue
		}
		t, err := a.loadPublicTheme(id)
		if err == nil {
			err = t.validate()
		}
		if err != nil {
			t.info.Error = err.Error()
		} else if id == active {
			effective = id
		}
		list = append(list, t.info)
	}
	if active != defaultPublicTheme {
		found := false
		for _, info := range list {
			if info.ID == active {
				found = true
				break
			}
		}
		if !found {
			list = append(list, publicThemeInfo{ID: active, Name: active, Error: "主题目录已移除"})
		}
	}
	previews := a.publicQuery().previewTargets()
	respond(w, map[string]any{"publicOrigin": a.origins.public, "active": active, "effective": effective, "themes": list, "previews": previews})
}

func (a *App) activateTheme(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string `json:"id"`
	}
	if !decodeSettingsJSON(w, r, &input, 1024, "无效的主题设置") {
		return
	}
	t, err := a.loadPublicTheme(input.ID)
	if err == nil {
		err = t.validate()
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err := a.publications.SetPublicTheme(input.ID); err != nil {
		fail(w, 500, "主题设置保存失败")
		return
	}
	a.themeStatus(w, r)
}

func (a *App) previewTheme(w http.ResponseWriter, r *http.Request) {
	t, err := a.loadPublicTheme(r.PathValue("id"))
	if readerRequest(r) && (err != nil || !t.info.ScriptsEnabled || t.validate() != nil) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodPost && !a.applyThemeDraft(w, r, &t) {
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Security-Policy", externalThemeCSP)
	u, err := previewTarget(r)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if u == nil {
		http.NotFound(w, r)
		return
	}
	a.serveView(w, r, u, &t)
}

func (a *App) effectivePublicTheme() publicTheme {
	if a.publications == nil {
		return builtinPublicTheme
	}
	return a.publicThemeFor(a.publications.PublicTheme())
}

func (a *App) publicThemeFor(id string) publicTheme {
	if candidate, err := a.loadPublicTheme(id); err == nil && (id == defaultPublicTheme || candidate.validate() == nil) {
		return candidate
	}
	return builtinPublicTheme
}

func (a *App) themeForRequest(r *http.Request, q *PublicQuery, preview *publicTheme) publicTheme {
	var t publicTheme
	if preview != nil {
		t = *preview
	} else {
		t = a.publicThemeFor(q.blog.PublicTheme)
	}
	if readerRequest(r) {
		t.readerOrigin = a.origins.public
	}
	return t
}

func writeThemedPage(w http.ResponseWriter, view string, data themeData, t publicTheme, preview bool, q *PublicQuery) {
	data.View = view
	data.Isolated = t.readerOrigin != ""
	// Missing optional layouts use built-in markup but keep the currently
	// selected theme's menu bindings, never another theme's saved menu.
	t.bindNavigation(&data, q)
	t, entry := t.resolveView(view)
	bound, err := t.withQuery(q)
	var body []byte
	if err == nil {
		body, err = bound.execute(entry, data)
	}
	if err != nil && !preview && t.info.ID != defaultPublicTheme {
		// data still contains only safe Markdown, not untrusted theme markup.
		t, entry = builtinPublicTheme.resolveView(view)
		if data.Page != nil {
			page := *data.Page
			page.Fields = t.pageFields.project(nil)
			data.Page = &page
		}
		body, err = t.execute(entry, data)
	}
	if err != nil {
		if preview && !data.Isolated {
			fail(w, 400, fmt.Sprintf("主题预览失败：%v", err))
		} else {
			fail(w, 500, "页面渲染失败")
		}
		return
	}
	if preview || t.info.ID != defaultPublicTheme {
		w.Header().Set("Content-Security-Policy", externalThemeCSP)
	}
	body = t.enhance(w, body, view, preview)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if view == "404" {
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write(body)
}

func (fields contentFields) summary(article *publication.Article, rendered *markdown.Result) themePost {
	post := themePost{Fields: fields.project(article.Fields), CoverURL: article.PublicCoverURL(), Sticky: article.Sticky, Format: article.Format, Excerpt: article.Summary,
		ID: article.ID, Title: article.Title, URL: publication.URL(article.ID), DateShort: article.PublishedAt.In(blogTimeZone).Format("01-02"),
		PublishedAt: article.PublishedAt, UpdatedAt: article.UpdatedAt, ShowUpdated: article.Revised,
		Words: article.Words, Tags: articleTerms(article.Tags, false), Categories: articleTerms(article.Categories, true)}
	if post.Format == "" {
		post.Format = "standard"
	}
	if post.Excerpt == "" && rendered != nil {
		post.Excerpt = rendered.Excerpt
	}
	return post
}
