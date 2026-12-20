package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"obblog/internal/publication"
)

// parsePluginAPIInput converts a read-only query string into capability input
// following the manifest's declared input fields. Unknown or repeated keys,
// invalid numbers and booleans are rejected instead of guessed.
func parsePluginAPIInput(fields contentFields, rawQuery string) (map[string]any, error) {
	if len(rawQuery) > 8<<10 {
		return nil, errors.New("查询参数过长")
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, errors.New("无效的查询参数")
	}
	allowed := make(map[string]themeSettingsField, len(fields))
	for _, field := range fields {
		allowed[field.ID] = field
	}
	input := map[string]any{}
	for key, list := range values {
		field, ok := allowed[key]
		if !ok {
			return nil, fmt.Errorf("不支持的查询参数 %q", key)
		}
		if len(list) != 1 || !utf8.ValidString(list[0]) || len(list[0]) > 2048 {
			return nil, errors.New("无效或重复的查询参数")
		}
		raw := list[0]
		switch field.Type {
		case "boolean":
			if raw != "true" && raw != "false" {
				return nil, fmt.Errorf("参数 %q 必须是 true 或 false", key)
			}
			input[key] = raw == "true"
		case "number":
			number, parseErr := strconv.ParseFloat(raw, 64)
			if parseErr != nil {
				return nil, fmt.Errorf("参数 %q 必须是数字", key)
			}
			input[key] = number
		case "text", "textarea", "select", "color", "url", "image":
			input[key] = raw
		default:
			return nil, fmt.Errorf("参数 %q 的类型不支持公开接口", key)
		}
	}
	resolved, _, err := resolveThemeFields(nil, "", []themeSettingsField(fields), input, nil)
	if err != nil {
		return nil, errors.New("查询参数不符合能力输入声明")
	}
	return resolved, nil
}

func (a *App) publicPluginAPI(w http.ResponseWriter, r *http.Request) {
	pluginID, endpointID := r.PathValue("plugin"), r.PathValue("endpoint")
	if !pluginIDPattern.MatchString(pluginID) || !pluginIDPattern.MatchString(endpointID) {
		fail(w, http.StatusNotFound, "未找到插件接口")
		return
	}
	entries, err := a.pluginCatalog()
	if err != nil {
		log.Printf("plugin API catalog: %v", err)
		fail(w, http.StatusServiceUnavailable, "插件暂不可用")
		return
	}
	var entry *pluginEntry
	for i := range entries {
		if entries[i].ID == pluginID {
			entry = &entries[i]
			break
		}
	}
	if entry == nil || entry.Error != "" {
		fail(w, http.StatusNotFound, "未找到插件接口")
		return
	}
	_, capability, ok := entry.Manifest.apiEndpoint(endpointID)
	if !ok {
		fail(w, http.StatusNotFound, "未找到插件接口")
		return
	}
	if a.publications == nil {
		fail(w, http.StatusServiceUnavailable, "插件暂不可用")
		return
	}
	record, _, err := a.publications.PluginRecord(pluginID)
	if err != nil {
		if errors.Is(err, publication.ErrInvalidStore) {
			a.notePluginError(pluginID, "插件配置文件格式无效")
		}
		fail(w, http.StatusServiceUnavailable, "插件暂不可用")
		return
	}
	if !record.Authorized || !record.Enabled {
		fail(w, http.StatusServiceUnavailable, "插件未启用")
		return
	}
	fields := contentFields(capability.Input)
	input, err := parsePluginAPIInput(fields, r.URL.RawQuery)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.checkMedia(fields, input); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := a.callPlugin(r.Context(), *entry, capability, input)
	if err != nil {
		log.Printf("plugin API %s/%s: %v", pluginID, endpointID, err)
		fail(w, http.StatusServiceUnavailable, "插件接口暂不可用")
		return
	}
	switch capability.Kind {
	case pluginKindCards:
		cards, parseErr := parsePluginCards(raw)
		if parseErr != nil {
			log.Printf("plugin API %s/%s invalid cards: %v", pluginID, endpointID, parseErr)
			a.notePluginError(pluginID, parseErr.Error())
			fail(w, http.StatusServiceUnavailable, "插件接口返回无效数据")
			return
		}
		respond(w, map[string]any{"items": cards})
	case pluginKindJSON:
		if err := validatePluginObjectOutput(raw, maxPluginJSONOutput); err != nil {
			log.Printf("plugin API %s/%s invalid JSON: %v", pluginID, endpointID, err)
			a.notePluginError(pluginID, err.Error())
			fail(w, http.StatusServiceUnavailable, "插件接口返回无效数据")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
	default:
		fail(w, http.StatusNotFound, "未找到插件接口")
	}
}
