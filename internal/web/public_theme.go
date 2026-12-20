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

	"obblog/internal/events"
	"obblog/internal/markdown"
	"obblog/internal/publication"
)

const defaultPublicTheme = "default"

var publicThemeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var themeAssetPath = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_./-]{0,255}$`)
var themeAssetTypes = map[string]string{
	".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
}

var themeViews = []string{"index", "post", "page"}

const themeAPIVersion = 2
const maxThemeFile = 1 << 20

type themeManifest struct {
	Resources          []themeResource         `json:"resources"`
	PublicOptions      []string                `json:"publicOptions"`
	Menus              []menuLocation          `json:"menus"`
	PostFields         contentFields           `json:"postFields"`
	PageFields         contentFields           `json:"pageFields"`
	WidgetAreas        []widgetArea            `json:"widgetAreas"`
	PluginDependencies []themePluginDependency `json:"pluginDependencies"`
	Name               string                  `json:"name"`
	Version            string                  `json:"version"`
	Description        string                  `json:"description"`
	APIVersion         int                     `json:"apiVersion"`
	Settings           *string                 `json:"settings"`
	PageTemplates      []pageTemplateSpec      `json:"pageTemplates"`
}

type publicThemeInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	HasSettings bool   `json:"hasSettings"`
	Error       string `json:"error,omitempty"`
	Warning     string `json:"warning,omitempty"`
}

type publicTheme struct {
	settingsFile           string
	layouts                *layoutCache
	warnings               []string
	resources              []themeResource
	publicOptions          []string
	menus                  []menuLocation
	postFields, pageFields contentFields
	widgetAreas            []widgetArea
	pluginDependencies     []themePluginDependency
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
type themeSite struct {
	Title, Description, Author, Footer, Mode, Accent string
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
	widgets                *widgetResolver
}

// Slot returns the widgets placed in a declared area, constructing that area
// on first access. A template that never reads a slot pays no query or plugin
// cost for it. Use this method for every area ID, including IDs with dots.
func (d themeData) Slot(name string) []themeWidget {
	if d.widgets == nil {
		return nil
	}
	return d.widgets.slot(name)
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
		menus:       []menuLocation{{ID: "primary", Label: "顶部导航"}, {ID: "footer", Label: "页脚导航"}},
		widgetAreas: []widgetArea{{ID: "post.after", Label: "文章底部"}, {ID: "footer", Label: "页脚"}},
		info:        publicThemeInfo{ID: defaultPublicTheme, Name: "OB Journal", Version: "2", Description: "内置默认主题", HasSettings: true},
		tmpl:        template.Must(template.New("public").Funcs(themeFunctions(defaultPublicTheme)).Option("missingkey=error").ParseFS(assets, "static/public.html")),
		schema:      schema,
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
		return nil, fmt.Errorf("无法读取 %s: %w", name, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("无法读取 %s 或文件过大", name)
	}
	return data, nil
}

// This projection reads the declaration only. HTML, editor starters and
// saved display options do not determine which fields a JSON API returns.
func (a *App) publicThemeFor(id string) publicTheme {
	if id != defaultPublicTheme {
		if root, err := a.openTheme(id); err == nil {
			defer root.Close()
			if t, err := a.themeCache.declaration(root, id); err == nil {
				return t
			}
		}
	}
	return builtinPublicTheme
}

func parseDeclaration(id string, data []byte) (publicTheme, error) {
	theme := publicTheme{info: publicThemeInfo{ID: id, Name: id}, layouts: &layoutCache{}}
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
	theme.widgetAreas = manifest.WidgetAreas
	if err := validateThemeWidgetAreas(theme.widgetAreas); err != nil {
		return theme, err
	}
	theme.pluginDependencies = manifest.PluginDependencies
	if err := validateThemePluginDependencies(theme.pluginDependencies); err != nil {
		return theme, err
	}
	if err := theme.postFields.validate(true); err != nil {
		return theme, err
	}
	if err := theme.pageFields.validate(false); err != nil {
		return theme, err
	}
	if manifest.Settings != nil {
		if *manifest.Settings == "" {
			return theme, errors.New("主题设置路径不能为空")
		}
		theme.settingsFile = *manifest.Settings
	}
	theme.resources, theme.publicOptions = manifest.Resources, manifest.PublicOptions
	if err := theme.checkResources(); err != nil {
		return theme, err
	}
	pages, err := declarePages(id, manifest.PageTemplates, theme.pageFields)
	theme.pageTemplates = pages
	return theme, err
}

// Settings and query functions are bound to a request, never to the shared layout.
func (a *App) loadPublicTheme(id string) (publicTheme, error) {
	if id == defaultPublicTheme {
		return a.bindThemeSettings(builtinPublicTheme, nil)
	}
	root, err := a.openTheme(id)
	if err != nil {
		return publicTheme{info: publicThemeInfo{ID: id, Name: id}}, errors.New("主题目录不存在或无法读取")
	}
	defer root.Close()
	t, err := a.themeCache.declaration(root, id)
	if err != nil {
		return t, err
	}
	if t.settingsFile != "" {
		t.schema, err = t.layouts.settings(root, t.settingsFile)
		if err != nil {
			return t, err
		}
		t.info.HasSettings = len(t.schema.Groups) > 0
	}
	return a.bindThemeSettings(t, root)
}

// Bind query helpers to a fresh clone. Both the fragment and its outer
// layout use that same clone, including when previewing an unsaved page.
func (a *App) executeLayout(t publicTheme, view string, data themeData, q *PublicQuery) ([]byte, error) {
	data.Options = t.options
	data.Media = t.mediaFor(data.View)
	name := view
	var item pageTemplate
	if view == "page" && data.Page != nil {
		item, _ = t.pageTemplate(data.Page.Template)
	}
	if t.info.ID != defaultPublicTheme {
		name += ".html"
		fragment := item.entry
		if item.Layout == "full" {
			name, fragment = item.entry, ""
		}
		var err error
		t.tmpl, err = a.layout(t, name, fragment, q)
		if err != nil {
			return nil, err
		}
	}
	if item.Layout == "full" {
		data.PageStyles = t.templateStyleLinks(item)
	} else if item.ID != "" {
		if item.entry != "" {
			body, err := executeHTML(t.tmpl, item.entry, data)
			if err != nil {
				return nil, err
			}
			data.Content = template.HTML(body)
		}
		data.Content = t.templateStyleLinks(item) + data.Content
	}
	return executeHTML(t.tmpl, name, data)
}

func executeHTML(tmpl *template.Template, name string, data themeData) ([]byte, error) {
	var out bytes.Buffer
	if err := tmpl.ExecuteTemplate(&out, name, data); err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(out.Bytes())) == 0 {
		return nil, fmt.Errorf("%s 输出为空", name)
	}
	return out.Bytes(), nil
}

func (a *App) validateTheme(t publicTheme) error {
	if t.info.ID != defaultPublicTheme {
		for _, key := range t.publicOptions {
			if _, ok := t.options[key]; !ok {
				return fmt.Errorf("公开选项不存在：%s", key)
			}
		}
		root, err := a.openTheme(t.info.ID)
		if err != nil {
			return err
		}
		defer root.Close()
		for _, res := range t.resources {
			file, err := openThemeFile(root, "assets/"+res.Path)
			if err != nil {
				return fmt.Errorf("无法读取主题资源 %q", res.Path)
			}
			file.Close()
		}
		if _, err := a.pageTemplateCatalog(t); err != nil {
			return err
		}
	}
	data := themeData{
		Site:    themeSite{Title: "示例博客"},
		Content: template.HTML("<p>示例正文</p>"), Headings: []markdown.Heading{{ID: "example", Text: "示例章节", Level: 2}},
	}
	stamp := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	article := &publication.Article{ID: strings.Repeat("1", 32), Path: "example.md", Title: "示例文章", Source: "示例正文", Enabled: true, PublishedAt: stamp, UpdatedAt: stamp, Revised: true}
	post := t.postFields.summary(article, nil)
	data.Pagination = pagination{Page: 1, Limit: defaultPostLimit, Total: 1, TotalPages: 1}
	trial := func(view string, fixture themeData) error {
		q := newPublicQuery(map[string]*publication.Article{article.Path: article}, publication.DefaultBlog(), 0)
		fixture.View = view
		fixture.widgets = &widgetResolver{cache: sampleWidgets(t, post)}
		t.bindNavigation(&fixture, q)
		_, err := a.executeLayout(t, view, fixture, q)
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
		if t.info.ID == defaultPublicTheme && t.tmpl.Lookup(view) == nil {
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
		if err := trial(view, fixture); err != nil && !errors.Is(err, errMissingView) {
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
	found := active == defaultPublicTheme
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || id == defaultPublicTheme || !publicThemeID.MatchString(id) {
			continue
		}
		t, err := a.loadPublicTheme(id)
		if id == active {
			found = true
			if err == nil {
				effective = id
			}
		}
		if err != nil {
			t.info.Error = err.Error()
		} else if r.Method == http.MethodGet {
			if e := a.validateTheme(t); e != nil {
				t.info.Warning = e.Error()
			}
		}
		list = append(list, t.info)
	}
	if !found {
		list = append(list, publicThemeInfo{ID: active, Name: active, Error: "主题目录已移除"})
	}
	previews := a.publicQuery().previewTargets()
	respond(w, map[string]any{"active": active, "effective": effective, "themes": list, "previews": previews})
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
		err = a.validateTheme(t)
	}
	if err == nil {
		err = a.checkThemePluginDependencies(t)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	previousID := a.publications.PublicTheme()
	previous, previousErr := a.loadPublicTheme(previousID)
	if err := a.publications.SetPublicTheme(input.ID); err != nil {
		fail(w, 500, "主题设置保存失败")
		return
	}
	if previousID != input.ID {
		revision := previousID
		if previousErr == nil {
			revision = themeRevision(previous)
		}
		a.emitEvent(events.ThemeDeactivated, previousID, revision)
		a.emitEvent(events.ThemeActivated, input.ID, themeRevision(t))
	}
	a.themeStatus(w, r)
}

func (a *App) previewTheme(w http.ResponseWriter, r *http.Request) {
	t, err := a.loadPublicTheme(r.PathValue("id"))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.Method == http.MethodPost && !a.applyThemeDraft(w, r, &t) {
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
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

// HTML and the default widget editor must agree, even when an installed
// theme or its settings can no longer be read. JSON projections stay separate.
func (a *App) servingTheme(active string) (publicTheme, string) {
	t, err := a.loadPublicTheme(active)
	if err != nil {
		return builtinPublicTheme, err.Error()
	}
	return t, ""
}

func (a *App) effectivePublicTheme() publicTheme {
	if a.publications == nil {
		return builtinPublicTheme
	}
	return a.publicThemeFor(a.publications.PublicTheme())
}

func (a *App) themeForRequest(q *PublicQuery, preview *publicTheme) publicTheme {
	if preview != nil {
		return *preview
	}
	t, _ := a.servingTheme(q.blog.PublicTheme)
	return t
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
