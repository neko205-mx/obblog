package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"

	"obblog/internal/events"
	"obblog/internal/publication"
)

// A theme is copied by value; settings and drafts are resolved into fresh maps.
// Never mutate a shared template or write settings while rendering a page.
func (a *App) bindThemeSettings(t publicTheme, root *os.Root) (publicTheme, error) {
	if !t.info.HasSettings {
		return t, nil
	}
	var saved map[string]any
	var err error
	if a.publications != nil {
		saved, t.storeRevision, err = a.publications.ThemeSettings(t.info.ID)
		if err != nil {
			if errors.Is(err, publication.ErrInvalidStore) {
				return t, err
			}
			return t, errors.New("无法读取已保存的主题设置")
		}
	}
	t.values, t.options, err = t.schema.resolveSettings(root, t.info.ID, saved, &t.warnings)
	if err != nil {
		return t, fmt.Errorf("已保存的主题设置无效：%w", err)
	}
	return t, nil
}

// The theme directory may be replaced while the editor is open. Bind the
// conditional write to the declaration as well as the site's stored revision.
func (t publicTheme) settingsRevision() string {
	h := sha256.New()
	h.Write([]byte(t.storeRevision))
	_ = json.NewEncoder(h).Encode(t.schema)
	return hex.EncodeToString(h.Sum(nil))
}

func (a *App) themeSettings(w http.ResponseWriter, r *http.Request) {
	t, err := a.loadPublicTheme(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if !t.info.HasSettings {
		fail(w, http.StatusNotFound, "该主题没有设置项")
		return
	}
	if r.Method == http.MethodPut {
		if !a.applyThemeDraft(w, r, &t) {
			return
		}
		t.warnings = nil
		t.storeRevision, err = a.publications.SetThemeSettings(t.info.ID, t.storeRevision, t.values)
		switch {
		case errors.Is(err, publication.ErrThemeSettingsConflict):
			fail(w, http.StatusConflict, err.Error())
			return
		case errors.Is(err, publication.ErrThemeSettingsTooLarge):
			fail(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		case err != nil:
			log.Printf("save theme settings: %v", err)
			fail(w, http.StatusInternalServerError, "主题设置保存失败，请检查磁盘空间与目录权限")
			return
		}
		a.emitEvent(events.ThemeSettingsUpdated, t.info.ID, t.settingsRevision())
	}
	slices.Sort(t.warnings)
	respond(w, map[string]any{
		"id": t.info.ID, "warnings": slices.Compact(t.warnings), "groups": t.schema.Groups, "values": t.values, "revision": t.settingsRevision(),
	})
}

// Both paths validate input. Preview renders only the selected view; a save
// checks all layouts before committing the new values.
func (a *App) applyThemeDraft(w http.ResponseWriter, r *http.Request, t *publicTheme) bool {
	if !t.info.HasSettings {
		fail(w, http.StatusNotFound, "该主题没有设置项")
		return false
	}
	var body json.RawMessage
	if !decodeSettingsJSON(w, r, &body, 512<<10, "无效的主题设置") {
		return false
	}
	var input struct {
		Revision string         `json:"revision"`
		Values   map[string]any `json:"values"`
	}
	if decodeThemeJSON(body, &input) != nil || input.Revision == "" || input.Values == nil {
		fail(w, http.StatusBadRequest, "请提供有效的设置值和修订号")
		return false
	}
	if input.Revision != t.settingsRevision() {
		fail(w, http.StatusConflict, publication.ErrThemeSettingsConflict.Error())
		return false
	}
	var root *os.Root
	var err error
	if t.info.ID != defaultPublicTheme {
		root, err = a.openTheme(t.info.ID)
		if err != nil {
			fail(w, http.StatusBadRequest, "主题目录不存在或无法读取")
			return false
		}
		defer root.Close()
	}
	t.values, t.options, err = t.schema.resolve(root, t.info.ID, input.Values)
	if err == nil {
		for _, group := range t.schema.Groups {
			if err = a.checkMedia(group.Fields, t.values); err != nil {
				break
			}
		}
	}
	if err == nil && r.Method == http.MethodPut {
		err = a.validateTheme(*t)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}
