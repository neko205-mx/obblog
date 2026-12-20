package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"reflect"

	"obblog/internal/publication"
)

// widgetRevisionToken binds an editable widget draft to the site composition,
// the actually active theme, and the target theme's area declarations. Theme
// switches do not change widgets.json, so the store revision alone cannot
// detect that an open draft now refers to another theme.
func widgetRevisionToken(t publicTheme, activeTheme, effectiveTheme, storeRevision string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", storeRevision, activeTheme, effectiveTheme, t.info.ID)
	_ = json.NewEncoder(h).Encode(t.widgetAreas)
	return hex.EncodeToString(h.Sum(nil))
}

type widgetEditorState struct {
	Active         string                                  `json:"active"`
	Theme          string                                  `json:"theme"`
	Revision       string                                  `json:"revision"`
	Areas          []widgetArea                            `json:"areas"`
	Widgets        map[string][]publication.WidgetInstance `json:"widgets"`
	Catalog        []widgetTypeDef                         `json:"catalog"`
	Warnings       []string                                `json:"warnings"`
	Unavailable    map[string]string                       `json:"unavailable"`
	RuntimeErrors  map[string]string                       `json:"runtimeErrors"`
	Usage          map[string]int                          `json:"usage"`
	Limits         map[string]int                          `json:"limits"`
	FallbackReason string                                  `json:"fallbackReason,omitempty"`
	Effective      string                                  `json:"effective,omitempty"`
}

type widgetUpdate struct {
	Revision string                                  `json:"revision"`
	Theme    string                                  `json:"theme"`
	Widgets  map[string][]publication.WidgetInstance `json:"widgets"`
}

// The query selects an explicit candidate on both GET and PUT. The body is
// only a precondition, never permission to redirect a stale current draft.
func (a *App) widgetSettings(w http.ResponseWriter, r *http.Request) {
	var input widgetUpdate
	writing := r.Method == http.MethodPut
	if writing {
		var raw json.RawMessage
		if !decodeSettingsJSON(w, r, &raw, 1<<20, "无效的小工具设置") {
			return
		}
		if decodeThemeJSON(raw, &input) != nil || input.Revision == "" || input.Theme == "" || input.Widgets == nil {
			fail(w, 400, "请提供小工具、主题和修订号")
			return
		}
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	target := params.Get("theme")
	if err != nil || len(params) > 0 && (len(params) != 1 || len(params["theme"]) != 1 || !publicThemeID.MatchString(target)) {
		fail(w, 400, "无效的编辑目标")
		return
	}
	active := a.publications.PublicTheme()
	theme, reason := a.servingTheme(active)
	effective := theme.info.ID
	if target != "" && target != effective {
		theme, err = a.loadPublicTheme(target)
		if err != nil {
			if writing {
				fail(w, 409, publication.ErrWidgetsConflict.Error())
			} else {
				fail(w, 400, "主题不可用："+err.Error())
			}
			return
		}
	}
	stored, rev, err := a.publications.Widgets()
	if err != nil {
		widgetStoreError(w, err)
		return
	}
	token := widgetRevisionToken(theme, active, effective, rev)
	if writing && (input.Theme != theme.info.ID || input.Revision != token) {
		fail(w, 409, publication.ErrWidgetsConflict.Error())
		return
	}
	declared := areaSet(theme.widgetAreas)
	for id, list := range input.Widgets {
		if !declared[id] || len(list) > publication.MaxWidgetsPerArea {
			fail(w, 400, fmt.Sprintf("未声明的区域或组件过多：%q", id))
			return
		}
	}
	catalog, warnings := a.widgetCatalog()
	state := widgetEditorState{Active: active, Effective: effective, FallbackReason: reason, Theme: theme.info.ID, Revision: token,
		Areas: append([]widgetArea{}, theme.widgetAreas...), Widgets: map[string][]publication.WidgetInstance{},
		Catalog: catalog, Warnings: warnings, Unavailable: map[string]string{}, Usage: map[string]int{"visible": 0, "other": 0},
		Limits: map[string]int{"areas": maxThemeWidgetAreas, "widgetsPerArea": publication.MaxWidgetsPerArea, "widgets": maxSiteWidgets},
	}
	// The snapshot is private to this request. Normalize each visible area once,
	// including omitted areas, but persist only explicitly submitted replacements.
	ids := map[string]bool{}
	for _, area := range theme.widgetAreas {
		previous := stored[area.ID]
		list, submitted := input.Widgets[area.ID]
		if !submitted {
			list = previous
		}
		visible := make([]publication.WidgetInstance, 0, len(list))
		for _, item := range list {
			clean, reason, err := a.editorWidget(item, previous, catalog)
			if err != nil {
				status := 500
				if submitted {
					status = 400
				}
				fail(w, status, fmt.Sprintf("小工具配置无效：区域 %s 的组件 %s：%v", area.ID, item.ID, err))
				return
			}
			if reason != "" {
				state.Unavailable[item.ID] = reason
			} else if _, _, ok := publication.PluginWidgetType(item.Type); ok {
				ids[item.ID] = true
			}
			visible = append(visible, clean)
		}
		state.Widgets[area.ID] = visible
		if submitted {
			stored[area.ID] = visible
		}
		state.Usage["visible"] += len(visible)
	}
	for id, list := range stored {
		if !declared[id] {
			state.Usage["other"] += len(list)
		}
	}
	state.Usage["total"] = state.Usage["visible"] + state.Usage["other"]
	state.RuntimeErrors = map[string]string{}
	a.pluginMu.Lock()
	for id := range ids {
		if message := a.widgetErrors[id]; message != "" {
			state.RuntimeErrors[id] = message
		}
	}
	a.pluginMu.Unlock()
	if writing {
		if state.Usage["total"] > maxSiteWidgets {
			fail(w, 400, fmt.Sprintf("全站最多放置 %d 个组件", maxSiteWidgets))
			return
		}
		// Re-resolve file-backed declarations immediately before commit. The store
		// checks the configured theme and raw widget revision under the same lock.
		current, _ := a.servingTheme(active)
		check := current
		if target != "" && target != current.info.ID {
			check, err = a.loadPublicTheme(target)
		}
		if err != nil || token != widgetRevisionToken(check, active, current.info.ID, rev) {
			fail(w, 409, publication.ErrWidgetsConflict.Error())
			return
		}
		next, err := a.publications.SetWidgets(rev, active, stored)
		if err != nil {
			widgetStoreError(w, err)
			return
		}
		state.Revision = widgetRevisionToken(theme, active, effective, next)
	}
	respond(w, state)
}

// An unavailable card may be reordered, renamed or removed. It is not a
// way to create arbitrary new widget types or bypass input validation.
func (a *App) editorWidget(item publication.WidgetInstance, previous []publication.WidgetInstance, catalog []widgetTypeDef) (publication.WidgetInstance, string, error) {
	title, err := normalizeWidgetTitle(item.Title)
	if err != nil {
		return item, "", err
	}
	item.Title = title
	def, ok := widgetTypeFromCatalog(catalog, item.Type)
	if ok {
		var values map[string]any
		values, err = def.resolve(item.Settings)
		if err == nil {
			err = a.checkMedia(def.Fields, values)
		}
		if err == nil {
			item.Settings = values
			return item, def.Unavailable, nil
		}
	} else {
		err = fmt.Errorf("未找到组件类型 %q", item.Type)
	}
	if _, _, plugin := publication.PluginWidgetType(item.Type); plugin {
		for _, old := range previous {
			if old.ID == item.ID && old.Type == item.Type && reflect.DeepEqual(old.Settings, item.Settings) {
				if !ok {
					return item, "插件未安装或能力不可用", nil
				}
				return item, "组件设置与插件当前声明不符", nil
			}
		}
	}
	return item, "", err
}

func widgetStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, publication.ErrWidgetsConflict):
		fail(w, 409, err.Error())
	case errors.Is(err, publication.ErrWidgetsTooLarge):
		fail(w, 413, err.Error())
	case errors.Is(err, publication.ErrInvalidWidgets):
		fail(w, 400, err.Error())
	case errors.Is(err, publication.ErrInvalidStore):
		fail(w, 500, "小工具配置文件格式无效，请修复后重试")
	default:
		log.Printf("widget store: %v", err)
		fail(w, 500, "小工具配置读写失败，请检查磁盘空间与目录权限")
	}
}
