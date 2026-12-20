package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"obblog/internal/publication"
)

const (
	maxThemeWidgetAreas = 16
	maxAreaWidgets      = 8
	maxSiteWidgets      = 32
	maxWidgetSettings   = 64 << 10
)

var widgetAreaPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+){0,3}$`)
var widgetInstanceID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// widgetArea is a theme-declared slot. The theme owns the position and markup;
// the site owns the ordered widgets placed in it.
type widgetArea struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type widgetTypeDef struct {
	ID           string        `json:"id"`
	Label        string        `json:"label"`
	Description  string        `json:"description"`
	DefaultTitle string        `json:"defaultTitle"`
	Fields       contentFields `json:"fields"`
	Plugin       string        `json:"plugin,omitempty"`
	Capability   string        `json:"capability,omitempty"`
	Unavailable  string        `json:"unavailable,omitempty"`
}

var publicWidgetTypes = func() []widgetTypeDef {
	defs := []widgetTypeDef{
		{
			ID: "author", Label: "作者简介", DefaultTitle: "关于作者",
			Description: "显示站点作者或单独填写的作者名称与 Markdown 简介。",
			Fields: contentFields{
				{ID: "name", Label: "名称", Type: "text", Default: "", Description: "留空时使用站点作者。"},
				{ID: "bio", Label: "简介", Type: "textarea", Default: "", Description: "支持 Markdown，不解析原始 HTML。"},
				{ID: "avatar", Label: "头像", Type: "image", Default: ""},
				{ID: "link", Label: "链接", Type: "url", Default: ""},
			},
		},
		{
			ID: "recent-posts", Label: "最近文章", DefaultTitle: "最近文章",
			Description: "按发布时间列出最新的已上线文章。",
			Fields: contentFields{
				{ID: "count", Label: "篇数", Type: "number", Min: floatPtr(1), Max: floatPtr(20), Default: float64(5)},
				{ID: "showDate", Label: "显示日期", Type: "boolean", Default: true},
			},
		},
		{
			ID: "tag-cloud", Label: "标签云", DefaultTitle: "标签",
			Description: "按文章数量列出已上线文章的标签。",
			Fields: contentFields{
				{ID: "limit", Label: "标签数量", Type: "number", Min: floatPtr(1), Max: floatPtr(50), Default: float64(20)},
				{ID: "showCount", Label: "显示文章数", Type: "boolean", Default: true},
			},
		},
		{
			ID: "categories", Label: "分类列表", DefaultTitle: "分类",
			Description: "按文章数量列出已上线文章的分类。",
			Fields: contentFields{
				{ID: "limit", Label: "分类数量", Type: "number", Min: floatPtr(1), Max: floatPtr(50), Default: float64(20)},
				{ID: "showCount", Label: "显示文章数", Type: "boolean", Default: true},
			},
		},
	}
	for i := range defs {
		if err := defs[i].Fields.validate(false); err != nil {
			panic(err)
		}
	}
	return defs
}()

func floatPtr(v float64) *float64 { return &v }

func widgetTypeByID(id string) (widgetTypeDef, bool) {
	for _, def := range publicWidgetTypes {
		if def.ID == id {
			return def, true
		}
	}
	return widgetTypeDef{}, false
}

func widgetTypeFromCatalog(catalog []widgetTypeDef, id string) (widgetTypeDef, bool) {
	for _, def := range catalog {
		if def.ID == id {
			return def, true
		}
	}
	return widgetTypeDef{}, false
}

// splitPluginWidgetType parses plugin:<pluginID>:<capabilityID> widget types.
func splitPluginWidgetType(typeID string) (pluginID, capabilityID string, ok bool) {
	parts := strings.Split(typeID, ":")
	if len(parts) != 3 || parts[0] != "plugin" || !pluginIDPattern.MatchString(parts[1]) || !pluginCapabilityPattern.MatchString(parts[2]) {
		return "", "", false
	}
	return parts[1], parts[2], true
}

func isPluginWidgetType(typeID string) bool {
	_, _, ok := splitPluginWidgetType(typeID)
	return ok
}

// widgetCatalog lists built-in widgets plus cards capabilities of installed
// plugins. It only reads manifests and site state and never starts a plugin.
func (a *App) widgetCatalog() ([]widgetTypeDef, []string) {
	catalog := append([]widgetTypeDef(nil), publicWidgetTypes...)
	var warnings []string
	entries, err := a.pluginCatalog()
	if err != nil {
		return catalog, []string{"无法读取插件目录：" + err.Error()}
	}
	var records map[string]publication.PluginRecord
	var stateErr error
	if a.publications == nil {
		stateErr = errors.New("发布数据不可用")
	} else {
		records, stateErr = a.publications.PluginRecords()
	}
	for _, entry := range entries {
		if entry.Error != "" {
			continue
		}
		for _, capability := range entry.Manifest.Capabilities {
			if capability.Kind != pluginKindCards {
				continue
			}
			def := widgetTypeDef{
				ID: "plugin:" + entry.ID + ":" + capability.ID, Label: capability.Label,
				Description: capability.Description, DefaultTitle: capability.Label,
				Fields: contentFields(capability.Input), Plugin: entry.ID, Capability: capability.ID,
			}
			switch {
			case stateErr != nil:
				def.Unavailable = "无法读取插件配置"
			default:
				record, ok := records[entry.ID]
				if !ok || !record.Authorized {
					def.Unavailable = "插件未授权"
				} else if !record.Enabled {
					def.Unavailable = "插件已停用"
				}
			}
			catalog = append(catalog, def)
		}
	}
	return catalog, warnings
}

func validateThemeWidgetAreas(areas []widgetArea) error {
	if len(areas) > maxThemeWidgetAreas {
		return fmt.Errorf("最多可声明 %d 个小工具区域", maxThemeWidgetAreas)
	}
	seen := make(map[string]bool, len(areas))
	for _, area := range areas {
		if !widgetAreaPattern.MatchString(area.ID) || !validThemeLabel(area.Label) || len(area.Description) > 500 || seen[area.ID] {
			return fmt.Errorf("无效或重复的小工具区域 %q", area.ID)
		}
		seen[area.ID] = true
	}
	return nil
}

func normalizeWidgetTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if !utf8.ValidString(title) || len(title) > 120 || strings.ContainsFunc(title, unicode.IsControl) {
		return "", errors.New("组件标题无效或超过 120 字节")
	}
	return title, nil
}

// resolve applies the same field validation and defaults as theme settings.
// Widget media uses site images or HTTPS links, never theme-local paths, since
// the composition is shared by every installed theme.
func (d widgetTypeDef) resolve(settings map[string]any) (map[string]any, error) {
	if settings == nil {
		settings = map[string]any{}
	}
	values, _, err := resolveThemeFields(nil, "", []themeSettingsField(d.Fields), settings, nil)
	if err != nil {
		return nil, err
	}
	if err := checkThemeValuesSize(values); err != nil {
		return nil, err
	}
	return values, nil
}

// themeWidgetCard is one validated item returned by a cards.list capability.
// Every field is a plain value escaped by html/template.
type themeWidgetCard struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Image string `json:"image"`
	Meta  string `json:"meta"`
}

// themeWidget is the structured data a slot exposes. Only Bio contains
// pre-rendered HTML, generated from safe Markdown; every other string is a
// plain value escaped by html/template.
type themeWidget struct {
	ID         string
	Type       string
	Title      string
	ShowDate   bool
	ShowCount  bool
	Author     *themeWidgetAuthor
	Posts      []themePost
	Tags       []archiveTerm
	Categories []archiveTerm
	Cards      []themeWidgetCard
}

type themeWidgetAuthor struct {
	Name      string
	Bio       template.HTML
	AvatarURL string
	URL       string
}

func widgetInt(value any, fallback int) int {
	switch n := value.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return fallback
}

func (q *PublicQuery) termCloud(category bool) []archiveTerm {
	if !q.termsReady {
		tags, categories := map[string]archiveTerm{}, map[string]archiveTerm{}
		for _, article := range q.posts {
			addTerms(tags, article.Tags)
			addTerms(categories, article.Categories)
		}
		q.allTags = archiveTerms(tags, postQuery{}, false)
		q.allCategories = archiveTerms(categories, postQuery{}, true)
		q.termsReady = true
	}
	list := q.allTags
	if category {
		list = q.allCategories
	}
	return append([]archiveTerm(nil), list...)
}

func (a *App) renderPluginWidget(instance publication.WidgetInstance, title, pluginID, capabilityID string, pluginCalls *int) (themeWidget, error) {
	entry, found, err := a.pluginEntryByID(pluginID)
	if err != nil {
		return themeWidget{}, errors.New("无法读取插件目录")
	}
	if !found {
		return themeWidget{}, errors.New("插件未安装")
	}
	if entry.Error != "" {
		return themeWidget{}, errors.New("插件清单无效")
	}
	capability, ok := entry.Manifest.capability(capabilityID)
	if !ok || capability.Kind != pluginKindCards {
		return themeWidget{}, errors.New("插件未提供该卡片能力")
	}
	fields := contentFields(capability.Input)
	settings, _, err := resolveThemeFields(nil, "", []themeSettingsField(fields), instance.Settings, nil)
	if err != nil {
		return themeWidget{}, errors.New("插件组件设置无效")
	}
	if err := a.checkMedia([]themeSettingsField(fields), settings); err != nil {
		return themeWidget{}, err
	}
	if *pluginCalls >= maxPluginWidgetCalls {
		return themeWidget{}, fmt.Errorf("每页最多调用 %d 次插件组件", maxPluginWidgetCalls)
	}
	*pluginCalls++
	raw, err := a.callPlugin(context.Background(), entry, capability, settings)
	if err != nil {
		return themeWidget{}, err
	}
	cards, err := parsePluginCards(raw)
	if err != nil {
		a.notePluginError(pluginID, err.Error())
		return themeWidget{}, err
	}
	return themeWidget{ID: instance.ID, Type: instance.Type, Title: title, Cards: cards}, nil
}

// renderWidget reuses PublicQuery so widget queries share the request cache,
// budget and visibility rules with template queries. Plugin widgets are only
// invoked for live public pages, never during previews or validation.
func (a *App) renderWidget(instance publication.WidgetInstance, q *PublicQuery, live bool, pluginCalls *int) (themeWidget, error) {
	if !widgetInstanceID.MatchString(instance.ID) {
		return themeWidget{}, errors.New("组件类型或标识无效")
	}
	title, err := normalizeWidgetTitle(instance.Title)
	if err != nil {
		return themeWidget{}, err
	}
	if pluginID, capabilityID, ok := splitPluginWidgetType(instance.Type); ok {
		if !live {
			return themeWidget{}, errors.New("预览不启动插件")
		}
		return a.renderPluginWidget(instance, title, pluginID, capabilityID, pluginCalls)
	}
	def, ok := widgetTypeByID(instance.Type)
	if !ok {
		return themeWidget{}, errors.New("组件类型或标识无效")
	}
	settings, err := def.resolve(instance.Settings)
	if err != nil {
		return themeWidget{}, err
	}
	widget := themeWidget{ID: instance.ID, Type: instance.Type, Title: title}
	switch instance.Type {
	case "author":
		name, _ := settings["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name = q.blog.Author
		}
		bio, _ := settings["bio"].(string)
		avatar, _ := settings["avatar"].(string)
		link, _ := settings["link"].(string)
		author := &themeWidgetAuthor{Name: name, AvatarURL: avatar, URL: link}
		if strings.TrimSpace(bio) != "" {
			rendered, err := renderStandalone(bio, q.articles, "")
			if err != nil {
				return themeWidget{}, errors.New("作者简介无法渲染")
			}
			author.Bio = template.HTML(strings.TrimSpace(rendered.HTML))
		}
		widget.Author = author
	case "recent-posts":
		count := widgetInt(settings["count"], 5)
		result, err := q.templateList(postQuery{Page: 1, Limit: count, OrderBy: "published", Order: "desc", recent: true})
		if err != nil {
			return themeWidget{}, err
		}
		widget.Posts = result.Items
		widget.ShowDate, _ = settings["showDate"].(bool)
	case "tag-cloud", "categories":
		category := instance.Type == "categories"
		limit := widgetInt(settings["limit"], 20)
		list := q.termCloud(category)
		if limit < len(list) {
			list = list[:limit]
		}
		if category {
			widget.Categories = list
		} else {
			widget.Tags = list
		}
		widget.ShowCount, _ = settings["showCount"].(bool)
	default:
		return themeWidget{}, errors.New("未知组件类型")
	}
	return widget, nil
}

// widgetsForTheme always returns every declared area (possibly empty) so
// templates using .Widgets.sidebar never hit a missing map key. One broken
// widget is omitted with a warning instead of failing the page.
func (a *App) widgetsForTheme(t publicTheme, q *PublicQuery, live bool) (map[string][]themeWidget, []string) {
	result := make(map[string][]themeWidget, len(t.widgetAreas))
	for _, area := range t.widgetAreas {
		result[area.ID] = []themeWidget{}
	}
	if len(t.widgetAreas) == 0 || a.publications == nil {
		return result, nil
	}
	stored, _, err := a.publications.Widgets()
	if err != nil {
		return result, []string{"无法读取小工具配置"}
	}
	var warnings []string
	pluginCalls := 0
	for _, area := range t.widgetAreas {
		for _, instance := range stored[area.ID] {
			widget, err := a.renderWidget(instance, q, live, &pluginCalls)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("区域 %s 的组件 %s 已隐藏：%v", area.ID, instance.ID, err))
				continue
			}
			result[area.ID] = append(result[area.ID], widget)
		}
	}
	return result, warnings
}

// sampleWidgets exercises every built-in widget branch and the cards template
// branch during theme validation without touching saved site configuration or
// starting any plugin process.
func sampleWidgets(t publicTheme, post themePost) map[string][]themeWidget {
	areas := make(map[string][]themeWidget, len(t.widgetAreas))
	for _, area := range t.widgetAreas {
		areas[area.ID] = []themeWidget{
			{ID: "sample-author", Type: "author", Title: "关于作者", Author: &themeWidgetAuthor{Name: "示例作者", Bio: template.HTML("<p>示例简介</p>"), URL: "/pages/about"}},
			{ID: "sample-recent", Type: "recent-posts", Title: "最近文章", ShowDate: true, Posts: []themePost{post}},
			{ID: "sample-tags", Type: "tag-cloud", Title: "标签", ShowCount: true, Tags: []archiveTerm{{Name: "示例标签", URL: "/archives?tag=example", Count: 1}}},
			{ID: "sample-categories", Type: "categories", Title: "分类", ShowCount: true, Categories: []archiveTerm{{Name: "示例分类", URL: "/archives?category=example", Count: 1}}},
			{ID: "sample-cards", Type: "plugin:sample:cards", Title: "示例卡片", Cards: []themeWidgetCard{{Title: "示例条目", URL: "https://example.com/", Image: "https://example.com/cover.png", Meta: "示例说明"}}},
		}
	}
	return areas
}
