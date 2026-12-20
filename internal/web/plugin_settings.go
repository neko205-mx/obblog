package web

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"unicode/utf8"

	"obblog/internal/publication"
)

type pluginAdminView struct {
	ID           string                    `json:"id"`
	Name         string                    `json:"name"`
	Version      string                    `json:"version"`
	Description  string                    `json:"description,omitempty"`
	APIVersion   int                       `json:"apiVersion,omitempty"`
	Error        string                    `json:"error,omitempty"`
	TimeoutMs    int                       `json:"timeoutMs,omitempty"`
	Capabilities []pluginCapability        `json:"capabilities,omitempty"`
	Config       contentFields             `json:"config,omitempty"`
	Secrets      []pluginSecretDef         `json:"secrets,omitempty"`
	Events       []pluginEventSubscription `json:"events,omitempty"`
	API          []pluginAPIEndpoint       `json:"api,omitempty"`
	Authorized   bool                      `json:"authorized"`
	Enabled      bool                      `json:"enabled"`
	Values       map[string]any            `json:"values"`
	SecretsSet   map[string]bool           `json:"secretsSet,omitempty"`
	Revision     string                    `json:"revision,omitempty"`
	Warnings     []string                  `json:"warnings,omitempty"`
	Running      bool                      `json:"running"`
	LastError    string                    `json:"lastError,omitempty"`
}

func (a *App) pluginAdminView(entry pluginEntry, record publication.PluginRecord, revision string) pluginAdminView {
	view := pluginAdminView{
		ID: entry.ID, Name: entry.Manifest.Name, Version: entry.Manifest.Version,
		Description: entry.Manifest.Description, APIVersion: entry.Manifest.APIVersion,
		Error: entry.Error, TimeoutMs: entry.Manifest.timeout(),
		Capabilities: entry.Manifest.Capabilities, Config: entry.Manifest.Config,
		Secrets: entry.Manifest.Secrets, Events: entry.Manifest.Events, API: entry.Manifest.API,
		Authorized: record.Authorized, Enabled: record.Enabled, Values: map[string]any{},
		Revision: revision,
	}
	if entry.Error != "" {
		view.Name = entry.ID
		view.TimeoutMs = 0
		view.Running, view.LastError = a.pluginRuntimeStatus(entry.ID)
		return view
	}
	view.SecretsSet = map[string]bool{}
	for _, secret := range entry.Manifest.Secrets {
		view.SecretsSet[secret.ID] = record.Secrets[secret.ID] != ""
	}
	var warnings []string
	values, _, err := resolveThemeFields(nil, entry.ID, []themeSettingsField(entry.Manifest.Config), record.Config, &warnings)
	if err != nil {
		warnings = append(warnings, "已保存的插件配置无法使用，暂用默认值")
		values, _, _ = resolveThemeFields(nil, entry.ID, []themeSettingsField(entry.Manifest.Config), nil, nil)
	}
	if values == nil {
		values = map[string]any{}
	}
	slices.Sort(warnings)
	view.Values = values
	view.Warnings = slices.Compact(warnings)
	view.Running, view.LastError = a.pluginRuntimeStatus(entry.ID)
	return view
}

func (a *App) pluginSettings(w http.ResponseWriter, r *http.Request) {
	if a.publications == nil {
		fail(w, http.StatusServiceUnavailable, "发布数据不可用")
		return
	}
	if r.Method == http.MethodGet {
		entries, err := a.pluginCatalog()
		if err != nil {
			fail(w, http.StatusInternalServerError, "无法读取插件目录："+err.Error())
			return
		}
		views := make([]pluginAdminView, 0, len(entries))
		for _, entry := range entries {
			if entry.Error != "" {
				views = append(views, a.pluginAdminView(entry, publication.PluginRecord{}, ""))
				continue
			}
			record, revision, err := a.publications.PluginRecord(entry.ID)
			if err != nil {
				pluginStoreFailure(w, err, "读取")
				return
			}
			views = append(views, a.pluginAdminView(entry, record, revision))
		}
		respond(w, map[string]any{
			"plugins": views,
			"events":  a.pluginEventStats(),
			"limits": map[string]int{
				"plugins": maxPlugins, "capabilities": maxPluginCapabilities, "fields": maxPluginFields,
				"timeoutMs": maxPluginTimeout, "dataBytes": publication.MaxPluginDataBytes,
			},
		})
		return
	}
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		fail(w, http.StatusMethodNotAllowed, "不支持的请求方法")
		return
	}
	id := r.PathValue("id")
	if !publication.ValidPluginID(id) {
		fail(w, http.StatusNotFound, "插件不存在")
		return
	}
	var input struct {
		Revision     string            `json:"revision"`
		Authorized   *bool             `json:"authorized"`
		Enabled      *bool             `json:"enabled"`
		Values       map[string]any    `json:"values"`
		Secrets      map[string]string `json:"secrets"`
		ClearSecrets []string          `json:"clearSecrets"`
	}
	if !decodeSettingsJSON(w, r, &input, 128<<10, "无效的插件设置") {
		return
	}
	if input.Revision == "" || input.Authorized == nil || input.Enabled == nil || input.Values == nil {
		fail(w, http.StatusBadRequest, "请提供插件授权、启用状态、配置值、修订号")
		return
	}
	entry, found, err := a.pluginEntryByID(id)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法读取插件目录")
		return
	}
	if !found {
		fail(w, http.StatusNotFound, "插件不存在")
		return
	}
	if entry.Error != "" {
		fail(w, http.StatusBadRequest, "插件清单无效："+entry.Error)
		return
	}
	current, currentRevision, err := a.publications.PluginRecord(id)
	if err != nil {
		pluginStoreFailure(w, err, "读取")
		return
	}
	if input.Revision != currentRevision {
		fail(w, http.StatusConflict, publication.ErrPluginConflict.Error())
		return
	}
	if *input.Enabled && !*input.Authorized {
		fail(w, http.StatusBadRequest, "启用插件前请先授权")
		return
	}
	fields := []themeSettingsField(entry.Manifest.Config)
	values, _, err := resolveThemeFields(nil, id, fields, input.Values, nil)
	if err != nil {
		fail(w, http.StatusBadRequest, "插件配置无效："+err.Error())
		return
	}
	if err := a.checkMedia(fields, values); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	rawValues, err := json.Marshal(values)
	if err != nil || len(rawValues) > publication.MaxPluginConfigBytes {
		fail(w, http.StatusBadRequest, "插件配置超过 64 KiB")
		return
	}
	declared := map[string]bool{}
	for _, secret := range entry.Manifest.Secrets {
		declared[secret.ID] = true
	}
	cleared := map[string]bool{}
	for _, key := range input.ClearSecrets {
		if !declared[key] || cleared[key] {
			fail(w, http.StatusBadRequest, "无效或重复的密钥清除项")
			return
		}
		cleared[key] = true
	}
	for key, value := range input.Secrets {
		if !declared[key] {
			fail(w, http.StatusBadRequest, "未声明的插件密钥："+key)
			return
		}
		if cleared[key] {
			fail(w, http.StatusBadRequest, "不能同时设置并清除同一个密钥")
			return
		}
		if value == "" || len(value) > publication.MaxPluginSecretLen || !utf8.ValidString(value) {
			fail(w, http.StatusBadRequest, "插件密钥无效或超过 4096 字节")
			return
		}
	}
	nextSecrets := map[string]string{}
	for _, secret := range entry.Manifest.Secrets {
		if value, ok := current.Secrets[secret.ID]; ok && value != "" {
			nextSecrets[secret.ID] = value
		}
	}
	for key := range cleared {
		delete(nextSecrets, key)
	}
	for key, value := range input.Secrets {
		nextSecrets[key] = value
	}
	record := publication.PluginRecord{Authorized: *input.Authorized, Enabled: *input.Enabled, Config: values, Secrets: nextSecrets}
	revision, err := a.publications.SetPluginRecord(id, input.Revision, record)
	if err != nil {
		switch {
		case errors.Is(err, publication.ErrPluginConflict):
			fail(w, http.StatusConflict, err.Error())
		case errors.Is(err, publication.ErrInvalidPluginState):
			fail(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, publication.ErrInvalidStore):
			pluginStoreFailure(w, err, "保存")
		default:
			log.Printf("save plugin %s: %v", id, err)
			fail(w, http.StatusInternalServerError, "插件设置保存失败，请检查磁盘空间与目录权限")
		}
		return
	}
	// Stop the current process so new authorization, config or secrets apply
	// on the next invocation and a disabled plugin cannot keep running.
	a.resetPluginClient(id)
	a.notePluginError(id, "")
	respond(w, a.pluginAdminView(entry, record, revision))
}

func pluginStoreFailure(w http.ResponseWriter, err error, action string) {
	if errors.Is(err, publication.ErrInvalidStore) {
		fail(w, http.StatusInternalServerError, "插件配置文件格式无效，请修复后重试")
		return
	}
	log.Printf("%s plugin store: %v", action, err)
	fail(w, http.StatusInternalServerError, "插件配置"+action+"失败，请检查磁盘空间与目录权限")
}
