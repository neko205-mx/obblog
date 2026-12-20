package web

import (
	"errors"
	"fmt"
	"html/template"
	"strings"
	"unicode"
	"unicode/utf8"

	"obblog/internal/publication"
)

const (
	maxThemeWidgetAreas = 16
	maxSiteWidgets      = 32
)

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
				{ID: "count", Label: "篇数", Type: "number", Min: floatPtr(1), Max: floatPtr(20), Integer: true, Default: float64(5)},
				{ID: "showDate", Label: "显示日期", Type: "boolean", Default: true},
			},
		},
		{
			ID: "tag-cloud", Label: "标签云", DefaultTitle: "标签",
			Description: "按文章数量列出已上线文章的标签。",
			Fields: contentFields{
				{ID: "limit", Label: "标签数量", Type: "number", Min: floatPtr(1), Max: floatPtr(50), Integer: true, Default: float64(20)},
				{ID: "showCount", Label: "显示文章数", Type: "boolean", Default: true},
			},
		},
		{
			ID: "categories", Label: "分类列表", DefaultTitle: "分类",
			Description: "按文章数量列出已上线文章的分类。",
			Fields: contentFields{
				{ID: "limit", Label: "分类数量", Type: "number", Min: floatPtr(1), Max: floatPtr(50), Integer: true, Default: float64(20)},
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

func widgetTypeFromCatalog(catalog []widgetTypeDef, id string) (widgetTypeDef, bool) {
	for _, def := range catalog {
		if def.ID == id {
			return def, true
		}
	}
	return widgetTypeDef{}, false
}

// widgetCatalog lists built-in widgets plus cards capabilities of installed
// plugins. It only reads manifests and site state and never starts a plugin.
func (a *App) widgetCatalog() ([]widgetTypeDef, []string) {
	catalog := append([]widgetTypeDef(nil), publicWidgetTypes...)
	warnings := []string{}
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
	if stateErr != nil {
		warnings = append(warnings, "无法读取插件配置，请检查插件管理页")
	}
	for _, entry := range entries {
		if entry.Error != "" {
			warnings = append(warnings, fmt.Sprintf("插件 %s：%s", entry.ID, entry.Error))
			continue
		}
		for _, capability := range entry.Manifest.Capabilities {
			if capability.Kind != pluginKindCards {
				continue
			}
			fields := append(contentFields{}, capability.Input...)
			def := widgetTypeDef{
				ID: "plugin:" + entry.ID + ":" + capability.ID, Label: capability.Label,
				Description: capability.Description, DefaultTitle: capability.Label,
				Fields: fields, Plugin: entry.ID, Capability: capability.ID,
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
		if !publication.ValidWidgetArea(area.ID) || !validThemeLabel(area.Label) || len(area.Description) > 500 || seen[area.ID] {
			return fmt.Errorf("无效或重复的小工具区域 %q", area.ID)
		}
		seen[area.ID] = true
	}
	return nil
}

func normalizeWidgetTitle(raw string) (string, error) {
	title := strings.TrimSpace(raw)
	if !utf8.ValidString(title) || len(title) > publication.MaxWidgetTitleBytes || strings.ContainsFunc(title, unicode.IsControl) {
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
