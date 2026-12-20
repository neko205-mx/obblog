package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"obblog/internal/publication"
)

func (a *App) widgetSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		t, ok := a.widgetsRequestTheme(w, r)
		if !ok {
			return
		}
		stored, revision, err := a.publications.Widgets()
		if err != nil {
			widgetStoreError(w, err)
			return
		}
		catalog, warnings := a.widgetCatalog()
		visible, widgetWarnings, err := a.visibleWidgets(t, stored, catalog)
		if err != nil {
			fail(w, http.StatusInternalServerError, "小工具配置无效："+err.Error())
			return
		}
		a.respondWidgets(w, t, visible, revision, catalog, append(warnings, widgetWarnings...))
		return
	}
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		fail(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		return
	}
	var body json.RawMessage
	if !decodeSettingsJSON(w, r, &body, 1<<20, "无效的小工具设置") {
		return
	}
	var input struct {
		Revision string                                  `json:"revision"`
		Theme    string                                  `json:"theme"`
		Widgets  map[string][]publication.WidgetInstance `json:"widgets"`
	}
	if decodeThemeJSON(body, &input) != nil || input.Revision == "" || input.Theme == "" || input.Widgets == nil {
		fail(w, http.StatusBadRequest, "请提供小工具、主题和修订号")
		return
	}
	t, err := a.loadPublicTheme(input.Theme)
	if err != nil {
		fail(w, http.StatusBadRequest, "主题不可用："+err.Error())
		return
	}
	stored, revision, err := a.publications.Widgets()
	if err != nil {
		widgetStoreError(w, err)
		return
	}
	if revision != input.Revision {
		fail(w, http.StatusConflict, publication.ErrWidgetsConflict.Error())
		return
	}
	catalog, warnings := a.widgetCatalog()
	declared := make(map[string]bool, len(t.widgetAreas))
	for _, area := range t.widgetAreas {
		declared[area.ID] = true
	}
	merged := cloneWidgetInstanceMap(stored)
	for area, list := range input.Widgets {
		if !declared[area] {
			fail(w, http.StatusBadRequest, fmt.Sprintf("当前主题没有声明小工具区域 %q", area))
			return
		}
		if len(list) > maxAreaWidgets {
			fail(w, http.StatusBadRequest, fmt.Sprintf("区域 %q 最多放置 %d 个组件", area, maxAreaWidgets))
			return
		}
		normalized, listWarnings, err := a.normalizeWidgetList(list, catalog, true)
		if err != nil {
			fail(w, http.StatusBadRequest, fmt.Sprintf("区域 %q：%v", area, err))
			return
		}
		warnings = append(warnings, listWarnings...)
		merged[area] = normalized
	}
	if err := validateWidgetIdentity(merged); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateWidgetCounts(merged); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	nextRevision, err := a.publications.SetWidgets(revision, merged)
	if err != nil {
		switch {
		case errors.Is(err, publication.ErrWidgetsConflict):
			fail(w, http.StatusConflict, err.Error())
		case errors.Is(err, publication.ErrWidgetsTooLarge):
			fail(w, http.StatusRequestEntityTooLarge, err.Error())
		case errors.Is(err, publication.ErrInvalidWidgets):
			fail(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, publication.ErrInvalidStore):
			fail(w, http.StatusInternalServerError, "小工具配置文件格式无效，请修复后重试")
		default:
			log.Printf("save widgets: %v", err)
			fail(w, http.StatusInternalServerError, "小工具设置保存失败，请检查磁盘空间与目录权限")
		}
		return
	}
	visible, widgetWarnings, err := a.visibleWidgets(t, merged, catalog)
	if err != nil {
		fail(w, http.StatusInternalServerError, "小工具配置无效："+err.Error())
		return
	}
	a.respondWidgets(w, t, visible, nextRevision, catalog, append(warnings, widgetWarnings...))
}

func (a *App) widgetsRequestTheme(w http.ResponseWriter, r *http.Request) (publicTheme, bool) {
	id := r.URL.Query().Get("theme")
	if id == "" {
		if a.publications == nil {
			id = defaultPublicTheme
		} else {
			id = a.publications.PublicTheme()
		}
	}
	t, err := a.loadPublicTheme(id)
	if err != nil {
		fail(w, http.StatusBadRequest, "主题不可用："+err.Error())
		return publicTheme{}, false
	}
	return t, true
}

func widgetStoreError(w http.ResponseWriter, err error) {
	if errors.Is(err, publication.ErrInvalidStore) {
		fail(w, http.StatusInternalServerError, "小工具配置文件格式无效，请修复后重试")
		return
	}
	log.Printf("read widgets: %v", err)
	fail(w, http.StatusInternalServerError, "无法读取小工具配置")
}

func cloneWidgetInstanceMap(source map[string][]publication.WidgetInstance) map[string][]publication.WidgetInstance {
	out := make(map[string][]publication.WidgetInstance, len(source))
	for area, list := range source {
		copied := make([]publication.WidgetInstance, len(list))
		for i, item := range list {
			settings := make(map[string]any, len(item.Settings))
			for key, value := range item.Settings {
				settings[key] = value
			}
			copied[i] = publication.WidgetInstance{ID: item.ID, Type: item.Type, Title: item.Title, Settings: settings}
		}
		out[area] = copied
	}
	return out
}

// normalizeWidgetList validates one area's widgets. A widget backed by a
// plugin that is not installed keeps its stored shape with a warning instead of
// making the admin editor or other widgets unusable; live rendering hides it.
func (a *App) normalizeWidgetList(list []publication.WidgetInstance, catalog []widgetTypeDef, strict bool) ([]publication.WidgetInstance, []string, error) {
	out := make([]publication.WidgetInstance, 0, len(list))
	var warnings []string
	for i, item := range list {
		if !widgetInstanceID.MatchString(item.ID) {
			return nil, nil, fmt.Errorf("第 %d 个组件的标识无效", i+1)
		}
		def, ok := widgetTypeFromCatalog(catalog, item.Type)
		if !ok {
			if !isPluginWidgetType(item.Type) {
				return nil, nil, fmt.Errorf("第 %d 个组件的类型 %q 不存在", i+1, item.Type)
			}
			title, err := normalizeWidgetTitle(item.Title)
			if err != nil {
				return nil, nil, fmt.Errorf("第 %d 个组件：%w", i+1, err)
			}
			settings := item.Settings
			if settings == nil {
				settings = map[string]any{}
			}
			raw, err := json.Marshal(settings)
			if err != nil || len(raw) > maxWidgetSettings {
				return nil, nil, fmt.Errorf("第 %d 个组件设置无效或过大", i+1)
			}
			out = append(out, publication.WidgetInstance{ID: item.ID, Type: item.Type, Title: title, Settings: settings})
			warnings = append(warnings, fmt.Sprintf("组件 %s 引用的插件不可用，公开页将隐藏该组件", item.ID))
			continue
		}
		title, err := normalizeWidgetTitle(item.Title)
		if err != nil {
			return nil, nil, fmt.Errorf("第 %d 个组件：%w", i+1, err)
		}
		settings, err := def.resolve(item.Settings)
		if err == nil {
			err = a.checkMedia([]themeSettingsField(def.Fields), settings)
		}
		if err != nil {
			if !strict && def.Plugin != "" {
				rawSettings := item.Settings
				if rawSettings == nil {
					rawSettings = map[string]any{}
				}
				out = append(out, publication.WidgetInstance{ID: item.ID, Type: item.Type, Title: title, Settings: rawSettings})
				warnings = append(warnings, fmt.Sprintf("组件 %s 的设置与插件当前声明不符，公开页将隐藏该组件", item.ID))
				continue
			}
			return nil, nil, fmt.Errorf("第 %d 个组件设置无效：%w", i+1, err)
		}
		out = append(out, publication.WidgetInstance{ID: item.ID, Type: item.Type, Title: title, Settings: settings})
		if def.Unavailable != "" {
			warnings = append(warnings, fmt.Sprintf("组件 %s 使用的插件不可用（%s），公开页将隐藏该组件", item.ID, def.Unavailable))
		}
	}
	return out, warnings, nil
}

func validateWidgetIdentity(areas map[string][]publication.WidgetInstance) error {
	seen := map[string]bool{}
	for _, list := range areas {
		for _, item := range list {
			if seen[item.ID] {
				return fmt.Errorf("组件标识 %q 重复", item.ID)
			}
			seen[item.ID] = true
		}
	}
	return nil
}

func validateWidgetCounts(areas map[string][]publication.WidgetInstance) error {
	total := 0
	for _, list := range areas {
		if len(list) > maxAreaWidgets {
			return fmt.Errorf("每个区域最多放置 %d 个组件", maxAreaWidgets)
		}
		total += len(list)
	}
	if total > maxSiteWidgets {
		return fmt.Errorf("小工具总数不能超过 %d 个", maxSiteWidgets)
	}
	return nil
}

// visibleWidgets projects only the current theme's declared areas. Stored
// widgets for other themes stay untouched in widgets.json.
func (a *App) visibleWidgets(t publicTheme, stored map[string][]publication.WidgetInstance, catalog []widgetTypeDef) (map[string][]publication.WidgetInstance, []string, error) {
	visible := make(map[string][]publication.WidgetInstance, len(t.widgetAreas))
	var warnings []string
	for _, area := range t.widgetAreas {
		list, areaWarnings, err := a.normalizeWidgetList(stored[area.ID], catalog, false)
		if err != nil {
			return nil, nil, fmt.Errorf("区域 %q：%w", area.ID, err)
		}
		if list == nil {
			list = []publication.WidgetInstance{}
		}
		visible[area.ID] = list
		warnings = append(warnings, areaWarnings...)
	}
	return visible, warnings, nil
}

func (a *App) respondWidgets(w http.ResponseWriter, t publicTheme, widgets map[string][]publication.WidgetInstance, revision string, catalog []widgetTypeDef, warnings []string) {
	areas := append([]widgetArea{}, t.widgetAreas...)
	if warnings == nil {
		warnings = []string{}
	}
	respond(w, map[string]any{
		"theme":    t.info.ID,
		"revision": revision,
		"areas":    areas,
		"widgets":  widgets,
		"catalog":  catalog,
		"warnings": warnings,
		"limits": map[string]int{
			"areas": maxThemeWidgetAreas, "widgetsPerArea": maxAreaWidgets, "widgets": maxSiteWidgets,
		},
	})
}
