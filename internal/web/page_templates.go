package web

import (
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"obblog/internal/markdown"
	"obblog/internal/publication"
)

const (
	friendsTemplateID = "default/friends"
	plainPageFormat   = "markdown"
	friendLinksFormat = "friend-links"
)

// A template supplies a starter document and either a fragment or a full page.
// Only values safe to copy into the page editor are serialized to clients.
type pageTemplate struct {
	Layout       string        `json:"layout"`
	Fields       contentFields `json:"fields,omitempty"`
	postsPerPage int
	ID           string `json:"id"`
	Label        string `json:"label"`
	Description  string `json:"description"`
	Title        string `json:"title"`
	Slug         string `json:"slug"`
	Source       string `json:"source"`
	Format       string `json:"format"`
	entry        string
	style        string
}

type pageTemplateSpec struct {
	Layout       string        `json:"layout"`
	Fields       contentFields `json:"fields"`
	PostsPerPage int           `json:"postsPerPage"`
	ID           string        `json:"id"`
	Label        string        `json:"label"`
	Description  string        `json:"description"`
	Title        string        `json:"title"`
	Slug         string        `json:"slug"`
	Format       string        `json:"format"`
	Style        string        `json:"style"`
}

var friendsPageTemplate = pageTemplate{
	ID: friendsTemplateID, Layout: "fragment", Label: "友情链接", Description: "从 Markdown 链接生成带头像和简介的响应式卡片。",
	Title: "友情链接", Slug: "friends", Format: friendLinksFormat,
	Source: "欢迎访问这些站点。\n\n- [示例博客](https://example.com/ \"这里填写一句简介\")\n- [另一站点](https://example.org/) — 简介写在链接后\n",
}

func declarePages(themeID string, specs []pageTemplateSpec, common contentFields) ([]pageTemplate, error) {
	seen := map[string]bool{}
	var result []pageTemplate
	for _, spec := range specs {
		item := pageTemplate{
			Layout: spec.Layout, Fields: spec.Fields, postsPerPage: spec.PostsPerPage,
			ID: themeID + "/" + spec.ID, Label: strings.TrimSpace(spec.Label), Description: strings.TrimSpace(spec.Description),
			Title: strings.TrimSpace(spec.Title), Slug: spec.Slug, Format: spec.Format,
		}
		if item.Layout == "" {
			item.Layout = "fragment"
		}
		if (item.Layout != "fragment" && item.Layout != "full") || item.postsPerPage < 0 || item.postsPerPage > maxPostLimit {
			return nil, fmt.Errorf("页面模板 %q 的 layout 或 postsPerPage 无效", spec.ID)
		}
		if err := combineFields(common, item.Fields).validate(false); err != nil {
			return nil, fmt.Errorf("页面模板 %q: %w", spec.ID, err)
		}
		if item.Title == "" {
			item.Title = item.Label
		}
		if item.Slug == "" {
			item.Slug = spec.ID
		}
		if item.Format == "" {
			item.Format = plainPageFormat
		}
		if !publication.ValidPageTemplate(item.ID) || seen[item.ID] || item.Label == "" || len(item.Label) > 120 || len(item.Title) > 120 || len(item.Description) > 500 || !publication.ValidPageTemplate(themeID+"/"+item.Slug) {
			return nil, fmt.Errorf("无效或重复的页面模板：%q", spec.ID)
		}
		if item.Format != plainPageFormat && item.Format != friendLinksFormat {
			return nil, fmt.Errorf("页面模板 %q 的 format 无效", spec.ID)
		}
		if spec.Style != "" {
			if !strings.EqualFold(path.Ext(spec.Style), ".css") || themeAssetType(spec.Style) == "" {
				return nil, fmt.Errorf("页面模板 %q 的 style 必须是主题 assets 内的 CSS 文件", spec.ID)
			}
			item.style = spec.Style
		}
		item.entry = "page-templates/" + spec.ID + ".html"
		seen[item.ID] = true
		result = append(result, item)
	}
	return result, nil
}

func (t publicTheme) pageTemplate(id string) (pageTemplate, bool) {
	if id == friendsTemplateID {
		return friendsPageTemplate, true
	}
	for _, item := range t.pageTemplates {
		if item.ID == id {
			return item, true
		}
	}
	return pageTemplate{}, false
}

// Starters are editor data. Do not open them when rendering a published page.
func (a *App) pageTemplateCatalog(t publicTheme) ([]pageTemplate, error) {
	entries := append([]pageTemplate{friendsPageTemplate}, t.pageTemplates...)
	if len(t.pageTemplates) == 0 {
		return entries, nil
	}
	root, err := a.openTheme(t.info.ID)
	if err != nil {
		return entries, err
	}
	defer root.Close()
	var warning error
	for i := 1; i < len(entries); i++ {
		item := &entries[i]
		if item.style != "" {
			f, err := openThemeFile(root, "assets/"+item.style)
			if err != nil {
				warning = fmt.Errorf("页面模板 %s 的样式文件不可用", item.ID)
			} else {
				f.Close()
			}
		}
		name := strings.TrimSuffix(item.entry, ".html") + ".md"
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		raw, err := readThemeFile(root, name, 32<<10)
		if err != nil || !utf8.Valid(raw) {
			warning = fmt.Errorf("无法读取 %s 的 UTF-8 初稿（最多 32 KiB）", name)
			continue
		}
		item.Source = string(raw)
	}
	return entries, warning
}

func (t publicTheme) acceptsPageTemplate(id string) bool {
	if id == "" || id == friendsTemplateID {
		return true
	}
	if !publication.ValidPageTemplate(id) {
		return false
	}
	_, ok := t.pageTemplate(id)
	return ok
}

func combineFields(common, local contentFields) contentFields {
	return append(append(contentFields(nil), common...), local...)
}

func (t publicTheme) fieldsFor(id string) contentFields {
	if item, ok := t.pageTemplate(id); ok && len(item.Fields) > 0 {
		return combineFields(t.pageFields, item.Fields)
	}
	return t.pageFields
}

// A declared feed is a bounded chronological query, not a new public route.
func (q *PublicQuery) populatePage(data *themeData, item pageTemplate, raw string) error {
	if item.postsPerPage == 0 {
		if raw != "" {
			return errors.New("此独立页不支持分页")
		}
		return nil
	}
	f, err := parsePostQuery(raw, "page")
	if err != nil {
		return err
	}
	f.Limit = item.postsPerPage
	f.recent = true
	result, err := q.templateList(f)
	if err != nil {
		return err
	}
	data.Posts = result.Items
	// Only the page number belongs in the link; page size is a template setting.
	data.Pagination = result.pagination
	advance := func(n int) string { return (postQuery{}).link(data.Page.URL, n) }
	if data.Pagination.PrevURL != "" {
		data.Pagination.PrevURL = advance(f.Page - 1)
	}
	if data.Pagination.NextURL != "" {
		data.Pagination.NextURL = advance(f.Page + 1)
	}
	return nil
}

func (t publicTheme) pageThemeData(blog *publication.Blog, page publication.BlogPage, rendered *markdown.Result) themeData {
	data := newThemeData(blog)
	projected := t.publicPage(&page)
	data.Page = &projected
	data.Content, data.Headings, data.FriendLinks = template.HTML(rendered.HTML), rendered.Headings, rendered.FriendLinks
	return data
}

func (t publicTheme) templateStyleLinks(item pageTemplate) template.HTML {
	var links strings.Builder
	if item.Format == friendLinksFormat {
		links.WriteString(`<link rel="stylesheet" href="/page-templates.css">`)
	}
	if item.style != "" {
		links.WriteString(`<link rel="stylesheet" href="` + template.HTMLEscapeString("/theme-assets/"+t.info.ID+"/"+item.style) + `">`)
	}
	return template.HTML(links.String())
}
