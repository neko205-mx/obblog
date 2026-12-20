package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"obblog/internal/publication"
)

type pluginListResponse struct {
	Plugins []pluginAdminView `json:"plugins"`
	Limits  map[string]int    `json:"limits"`
}

type widgetStateForTest struct {
	Theme    string                                  `json:"theme"`
	Revision string                                  `json:"revision"`
	Areas    []widgetArea                            `json:"areas"`
	Widgets  map[string][]publication.WidgetInstance `json:"widgets"`
	Catalog  []widgetTypeDef                         `json:"catalog"`
	Warnings []string                                `json:"warnings"`
	Limits   map[string]int                          `json:"limits"`
}

func pluginList(t *testing.T, h http.Handler) pluginListResponse {
	t.Helper()
	w := editRequest(h, "GET", "/admin/api/plugins", nil)
	if w.Code != 200 {
		t.Fatalf("plugin list: %d %s", w.Code, w.Body.String())
	}
	var result pluginListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func pluginViewFor(t *testing.T, h http.Handler, id string) pluginAdminView {
	t.Helper()
	for _, view := range pluginList(t, h).Plugins {
		if view.ID == id {
			return view
		}
	}
	t.Fatalf("plugin %q not listed", id)
	return pluginAdminView{}
}

func putPlugin(t *testing.T, h http.Handler, id, revision string, authorized, enabled bool, values map[string]any, secrets map[string]string, clear []string) *httptest.ResponseRecorder {
	t.Helper()
	if values == nil {
		values = map[string]any{}
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	body := map[string]any{
		"revision": revision, "authorized": authorized, "enabled": enabled,
		"values": values, "secrets": secrets,
	}
	if clear != nil {
		body["clearSecrets"] = clear
	}
	return editRequest(h, "PUT", "/admin/api/plugins/"+id, body)
}

func enablePluginForTest(t *testing.T, h http.Handler, id string, values map[string]any, secrets map[string]string) pluginAdminView {
	t.Helper()
	current := pluginViewFor(t, h, id)
	w := putPlugin(t, h, id, current.Revision, true, true, values, secrets, nil)
	if w.Code != 200 {
		t.Fatalf("enable plugin %s: %d %s", id, w.Code, w.Body.String())
	}
	var view pluginAdminView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func updatePlugin(t *testing.T, h http.Handler, id string, authorized, enabled bool, values map[string]any, secrets map[string]string, clear []string) pluginAdminView {
	t.Helper()
	current := pluginViewFor(t, h, id)
	w := putPlugin(t, h, id, current.Revision, authorized, enabled, values, secrets, clear)
	if w.Code != 200 {
		t.Fatalf("update plugin %s: %d %s", id, w.Code, w.Body.String())
	}
	var view pluginAdminView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func readWidgetsState(t *testing.T, h http.Handler, theme string) widgetStateForTest {
	t.Helper()
	w := editRequest(h, "GET", "/admin/api/widgets?theme="+theme, nil)
	if w.Code != 200 {
		t.Fatalf("widgets state: %d %s", w.Code, w.Body.String())
	}
	var state widgetStateForTest
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func saveWidgets(t *testing.T, h http.Handler, theme string, widgets map[string]any) widgetStateForTest {
	t.Helper()
	state := readWidgetsState(t, h, theme)
	w := editRequest(h, "PUT", "/admin/api/widgets", map[string]any{"revision": state.Revision, "theme": theme, "widgets": widgets})
	if w.Code != 200 {
		t.Fatalf("save widgets: %d %s", w.Code, w.Body.String())
	}
	var saved widgetStateForTest
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func pluginWidgetBody(id, mode string, delayMs, count int, marker string) map[string]any {
	return map[string]any{
		"id": id, "type": "plugin:testplugin:cards", "title": "歌单",
		"settings": map[string]any{"mode": mode, "delayMs": delayMs, "count": count, "marker": marker},
	}
}

func requestJSON(t *testing.T, a *App, method, path string, body any) (int, map[string]any, string) {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	r := httptest.NewRequest(method, path, reader)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	text := w.Body.String()
	var parsed map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &parsed)
	return w.Code, parsed, text
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition not reached before timeout")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func waitProcessDead(t *testing.T, pid int) {
	t.Helper()
	waitFor(t, 2*time.Second, func() bool { return !processAlive(pid) })
}

func TestPluginManifestValidationAndThemeDependencies(t *testing.T) {
	base := `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`
	if manifest, err := parsePluginManifest("demo", []byte(base)); err != nil || manifest.timeout() != defaultPluginTimeout || manifest.Capabilities[0].ID != "cards" {
		t.Fatalf("valid manifest rejected: %+v %v", manifest, err)
	}
	for name, raw := range map[string]string{
		"wrong api version":         `{"name":"P","version":"1","apiVersion":2,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
		"traversal exec":            `{"name":"P","version":"1","apiVersion":1,"exec":"../p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
		"unsupported kind":          `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"network.fetch","version":1,"label":"Cards"}]}`,
		"unsupported kind version":  `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":2,"label":"Cards"}]}`,
		"duplicate capability":      `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"A"},{"id":"cards","kind":"json.read","version":1,"label":"B"}]}`,
		"event handler with inputs": `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"h","kind":"event.handler","version":1,"label":"H","input":[{"id":"x","label":"X","type":"text","default":""}]}]}`,
		"event bound to cards":      `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}],"events":[{"type":"post.published","capability":"cards"}]}`,
		"unknown event":             `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"h","kind":"event.handler","version":1,"label":"H"}],"events":[{"type":"site.exploded","capability":"h"}]}`,
		"api on event handler":      `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"h","kind":"event.handler","version":1,"label":"H"}],"api":[{"id":"run","capability":"h"}]}`,
		"api path traversal":        `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}],"api":[{"id":"../admin","capability":"cards"}]}`,
		"invalid secret id":         `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","secrets":[{"id":"BAD-KEY","label":"Bad"}],"capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
		"short timeout":             `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","timeoutMs":50,"capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
		"empty label":               `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":""}]}`,
		"duplicate config field":    `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","config":[{"id":"x","label":"X","type":"text","default":""},{"id":"x","label":"Y","type":"text","default":""}],"capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
		"unknown manifest field":    `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","extra":true,"capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
		"null default":              `{"name":"P","version":"1","apiVersion":1,"exec":"p.sh","config":[{"id":"x","label":"X","type":"text","default":null}],"capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"Cards"}]}`,
	} {
		if _, err := parsePluginManifest("demo", []byte(raw)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := parsePluginManifest("BAD_ID", []byte(base)); err == nil {
		t.Fatal("invalid plugin ID accepted")
	}

	themeBase := `{"name":"T","version":"1","apiVersion":2,"pluginDependencies":[{"id":"demo","capability":"cards","version":1,"required":true}]}`
	if theme, err := parseDeclaration("t", []byte(themeBase)); err != nil || len(theme.pluginDependencies) != 1 {
		t.Fatalf("valid theme dependency rejected: %+v %v", theme, err)
	}
	for name, raw := range map[string]string{
		"missing required": `{"name":"T","version":"1","apiVersion":2,"pluginDependencies":[{"id":"demo","capability":"cards","version":1}]}`,
		"bad capability":   `{"name":"T","version":"1","apiVersion":2,"pluginDependencies":[{"id":"demo","capability":"../cards","version":1,"required":true}]}`,
		"zero version":     `{"name":"T","version":"1","apiVersion":2,"pluginDependencies":[{"id":"demo","capability":"cards","version":0,"required":true}]}`,
		"duplicate":        `{"name":"T","version":"1","apiVersion":2,"pluginDependencies":[{"id":"demo","capability":"cards","version":1,"required":true},{"id":"demo","capability":"cards","version":1,"required":false}]}`,
	} {
		if _, err := parseDeclaration("t", []byte(raw)); err == nil {
			t.Fatalf("invalid theme dependency accepted: %s", name)
		}
	}

	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	if w := publicGet(a, "/admin/api/plugins"); w.Code != 401 {
		t.Fatalf("plugin admin list not protected: %d", w.Code)
	}
	if w := publicGet(a, "/admin/plugins.mjs"); w.Code != 401 {
		t.Fatalf("plugin admin module not protected: %d", w.Code)
	}
	// Create a required-dependency theme and an optional-dependency theme from plain-journal.
	installThemes(t, data)
	for name, required := range map[string]bool{"required-theme": true, "optional-theme": false} {
		dest := filepath.Join(data, "themes", name)
		if err := os.CopyFS(dest, os.DirFS(filepath.Join(data, "themes", "plain-journal"))); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dest, "theme.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest map[string]any
		if err := json.Unmarshal(raw, &manifest); err != nil {
			t.Fatal(err)
		}
		manifest["pluginDependencies"] = []any{map[string]any{"id": "testplugin", "capability": "cards", "version": 1, "required": required}}
		encoded, _ := json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(dest, "theme.json"), encoded, 0600); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(id string) *httptest.ResponseRecorder {
		return editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id})
	}
	if w := activate("required-theme"); w.Code != 400 || !strings.Contains(w.Body.String(), "缺少必需插件依赖") || !strings.Contains(w.Body.String(), "插件未安装") {
		t.Fatalf("missing required plugin allowed: %d %s", w.Code, w.Body.String())
	}
	if w := activate("optional-theme"); w.Code != 200 {
		t.Fatalf("optional dependency blocked activation: %d %s", w.Code, w.Body.String())
	}
	if w := editRequest(h, "GET", "/admin/theme-preview/required-theme?path=/", nil); w.Code != 200 {
		t.Fatalf("preview with missing required plugin failed: %d %s", w.Code, w.Body.String())
	}
	if log := pluginStartedLog(t, data, "testplugin"); log != "" {
		t.Fatal("plugin process started during preview or scan")
	}
	if w := activate("default"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	// Executable checks fail with explicit manifest/exec errors.
	pluginDir := filepath.Join(data, "plugins", "broken")
	if err := os.MkdirAll(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	status := editRequest(h, "GET", "/admin/api/plugins", nil)
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"id":"broken"`) || !strings.Contains(status.Body.String(), "可执行文件不存在") {
		t.Fatalf("broken plugin not reported: %d %s", status.Code, status.Body.String())
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "p.sh"), []byte("#!/bin/sh\nexit 0\n"), 0640); err != nil {
		t.Fatal(err)
	}
	if status := pluginList(t, h); !strings.Contains(statusJSON(status), "没有执行权限") {
		t.Fatalf("non-executable plugin not reported: %+v", status)
	}
	if err := os.Chmod(filepath.Join(pluginDir, "p.sh"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(pluginDir, "p.sh"), filepath.Join(pluginDir, "link.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(strings.Replace(base, `"p.sh"`, `"link.sh"`, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if status := pluginList(t, h); !strings.Contains(statusJSON(status), "可执行文件不存在") {
		t.Fatalf("symlink executable not rejected: %+v", status)
	}
	if err := os.RemoveAll(pluginDir); err != nil {
		t.Fatal(err)
	}

	// Missing plugin, unauthorized plugin and disabled plugin each refuse activation
	// with a reason; none of these operations start the plugin process.
	installTestPlugin(t, data, "testplugin", 1000)
	if w := activate("required-theme"); w.Code != 400 || !strings.Contains(w.Body.String(), "插件未授权") {
		t.Fatalf("unapproved plugin satisfied dependency: %d %s", w.Code, w.Body.String())
	}
	view := pluginViewFor(t, h, "testplugin")
	if w := putPlugin(t, h, "testplugin", view.Revision, true, false, map[string]any{}, nil, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := activate("required-theme"); w.Code != 400 || !strings.Contains(w.Body.String(), "插件已停用") {
		t.Fatalf("disabled plugin satisfied dependency: %d %s", w.Code, w.Body.String())
	}
	enablePluginForTest(t, h, "testplugin", map[string]any{}, nil)
	if w := activate("required-theme"); w.Code != 200 {
		t.Fatalf("satisfied dependency refused: %d %s", w.Code, w.Body.String())
	}
	if log := pluginStartedLog(t, data, "testplugin"); log != "" {
		t.Fatal("plugin process started during activation")
	}
	if w := editRequest(h, "GET", "/admin/theme-preview/required-theme?path=/", nil); w.Code != 200 {
		t.Fatalf("preview failed: %d %s", w.Code, w.Body.String())
	}
	if log := pluginStartedLog(t, data, "testplugin"); log != "" {
		t.Fatal("plugin process started during preview after activation")
	}
}

func statusJSON(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestPluginSettingsSecretsValidationAndPersistence(t *testing.T) {
	a, _, data := publishFixture(t)
	installTestPlugin(t, data, "testplugin", 1000)
	h := testHandler(t, a)
	list := pluginList(t, h)
	if len(list.Plugins) != 1 || list.Plugins[0].Name != "测试插件" || list.Plugins[0].Version != "1.2.3" {
		t.Fatalf("plugin list: %+v", list)
	}
	initial := list.Plugins[0]
	if initial.Authorized || initial.Enabled || initial.Revision == "" || initial.Values["label"] != "default-label" || initial.Values["eventMode"] != "ok" || initial.SecretsSet["token"] {
		t.Fatalf("initial plugin state: %+v", initial)
	}
	if list.Limits["dataBytes"] != publication.MaxPluginDataBytes || list.Limits["plugins"] != maxPlugins {
		t.Fatalf("limits: %+v", list.Limits)
	}
	badCases := []struct {
		name string
		body map[string]any
	}{
		{"stale revision", map[string]any{"revision": "stale", "authorized": true, "enabled": false, "values": map[string]any{}}},
		{"enable without authorize", map[string]any{"revision": initial.Revision, "authorized": false, "enabled": true, "values": map[string]any{}}},
		{"missing values", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false}},
		{"unknown config field", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{"nope": 1}}},
		{"wrong config type", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{"label": 5}}},
		{"unknown secret", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{}, "secrets": map[string]any{"nope": "x"}}},
		{"empty secret", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{}, "secrets": map[string]any{"token": ""}}},
		{"clear unknown secret", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{}, "clearSecrets": []any{"nope"}}},
		{"set and clear same secret", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{}, "secrets": map[string]any{"token": "x"}, "clearSecrets": []any{"token"}}},
		{"oversized secret", map[string]any{"revision": initial.Revision, "authorized": true, "enabled": false, "values": map[string]any{}, "secrets": map[string]any{"token": strings.Repeat("x", publication.MaxPluginSecretLen+1)}}},
	}
	for _, tc := range badCases {
		w := editRequest(h, "PUT", "/admin/api/plugins/testplugin", tc.body)
		if w.Code != 400 && w.Code != 409 {
			t.Fatalf("%s accepted: %d %s", tc.name, w.Code, w.Body.String())
		}
		if tc.name == "stale revision" && w.Code != 409 {
			t.Fatalf("stale revision returned %d: %s", w.Code, w.Body.String())
		}
	}
	// Failed writes never consumed the revision or changed state.
	if again := pluginViewFor(t, h, "testplugin"); again.Revision != initial.Revision || again.Authorized {
		t.Fatalf("failed validation changed state: %+v", again)
	}
	const secret = "SECRET_TOP_123"
	w := putPlugin(t, h, "testplugin", initial.Revision, true, true, map[string]any{"label": "LABEL_SITE", "eventMode": "ok"}, map[string]string{"token": secret}, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("secret leaked or save failed: %d %s", w.Code, w.Body.String())
	}
	var saved pluginAdminView
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Authorized || !saved.Enabled || saved.Values["label"] != "LABEL_SITE" || !saved.SecretsSet["token"] || saved.Revision == initial.Revision {
		t.Fatalf("saved plugin view: %+v", saved)
	}
	if listing := editRequest(h, "GET", "/admin/api/plugins", nil); listing.Code != 200 || strings.Contains(listing.Body.String(), secret) {
		t.Fatalf("admin list leaked secret: %d %s", listing.Code, listing.Body.String())
	}
	statePath := filepath.Join(pluginStoreDir(t, data), "plugins.json")
	raw, err := os.ReadFile(statePath)
	if err != nil || !strings.Contains(string(raw), "LABEL_SITE") || !strings.Contains(string(raw), secret) {
		t.Fatalf("persisted plugin state missing: %s %v", raw, err)
	}
	if info, err := os.Stat(statePath); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("plugin state permissions too open: %v %v", info, err)
	}
	// The configured plugin runs with the stored config and secret, and the
	// public JSON never includes the secret itself.
	code, body, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json", nil)
	if code != 200 || body["configValue"] != "LABEL_SITE" || body["hasSecret"] != true || body["secretLen"] != float64(len(secret)) || strings.Contains(text, secret) {
		t.Fatalf("plugin json API: %d %s", code, text)
	}
	// State survives restart.
	rt := reopenRuntime(t, data)
	reopened := testHandler(t, rt.app)
	afterRestart := pluginViewFor(t, reopened, "testplugin")
	if !afterRestart.Authorized || !afterRestart.Enabled || afterRestart.Values["label"] != "LABEL_SITE" || !afterRestart.SecretsSet["token"] || strings.Contains(statusJSON(afterRestart), secret) {
		t.Fatalf("plugin state not restored: %+v", afterRestart)
	}
	// Disabling stops the process and makes public plugin endpoints unavailable.
	pids := pluginStartedPIDs(t, data, "testplugin")
	if len(pids) == 0 {
		t.Fatal("plugin was never started")
	}
	disabled := updatePlugin(t, h, "testplugin", true, false, map[string]any{"label": "LABEL_SITE", "eventMode": "ok"}, nil, nil)
	if disabled.Enabled || !disabled.Authorized || !disabled.SecretsSet["token"] {
		t.Fatalf("disable result: %+v", disabled)
	}
	waitProcessDead(t, pids[len(pids)-1])
	if code, _, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json", nil); code != 503 || !strings.Contains(text, "插件未启用") {
		t.Fatalf("disabled plugin endpoint: %d %s", code, text)
	}
	// Clearing a secret keeps configuration while removing the stored value.
	cleared := updatePlugin(t, h, "testplugin", true, false, map[string]any{}, nil, []string{"token"})
	if cleared.SecretsSet["token"] {
		t.Fatalf("secret not cleared: %+v", cleared)
	}
	// A damaged state file is reported explicitly, never overwritten, and the
	// rest of the site stays available.
	original, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	damaged := []byte(`{"version":2,"plugins":{"testplugin":{"authorized":false,"enabled":true,"config":{},"secrets":{},"nonce":"x"}}}`)
	if err := os.WriteFile(statePath, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "GET", "/admin/api/plugins", nil); w.Code != 500 || !strings.Contains(w.Body.String(), "插件配置文件格式无效") {
		t.Fatalf("damaged plugin state hidden: %d %s", w.Code, w.Body.String())
	}
	if w := editRequest(h, "GET", "/admin/api/vault", nil); w.Code != 200 {
		t.Fatalf("admin unavailable after damaged plugin state: %d", w.Code)
	}
	if w := publicGet(a, "/"); w.Code != 200 {
		t.Fatal("public site unavailable after damaged plugin state")
	}
	if got, err := os.ReadFile(statePath); err != nil || string(got) != string(damaged) {
		t.Fatal("damaged plugin state was overwritten")
	}
	if err := os.WriteFile(statePath, original, 0600); err != nil {
		t.Fatal(err)
	}
	// Write failures are reported explicitly and leave the previous state intact.
	if os.Geteuid() != 0 {
		storeDir := pluginStoreDir(t, data)
		if err := os.Chmod(storeDir, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(storeDir, 0700) })
		current := pluginViewFor(t, h, "testplugin")
		w := putPlugin(t, h, "testplugin", current.Revision, true, true, map[string]any{}, nil, nil)
		if w.Code != 500 || !strings.Contains(w.Body.String(), "插件设置保存失败") {
			t.Fatalf("write failure not explicit: %d %s", w.Code, w.Body.String())
		}
		if err := os.Chmod(storeDir, 0700); err != nil {
			t.Fatal(err)
		}
		if after := pluginViewFor(t, h, "testplugin"); after.Revision != current.Revision || after.Enabled {
			t.Fatalf("failed write changed plugin state: %+v", after)
		}
	}
}

func TestPluginWidgetsPreviewAndNamespacedAPI(t *testing.T) {
	a, _, data := publishFixture(t)
	installThemes(t, data)
	installTestPlugin(t, data, "testplugin", 1000)
	h := testHandler(t, a)
	first := publishForTest(t, a, "first.md", nil)
	// Before authorization the catalog still describes the widget but marks it unavailable.
	before := readWidgetsState(t, h, "plain-journal")
	foundPluginWidget := false
	for _, def := range before.Catalog {
		if def.ID == "plugin:testplugin:cards" {
			foundPluginWidget = true
			if def.Unavailable == "" || def.Label != "测试卡片" || len(def.Fields) != 4 {
				t.Fatalf("unavailable plugin widget catalog: %+v", def)
			}
		}
	}
	if !foundPluginWidget {
		t.Fatal("plugin widget missing from catalog")
	}
	const secret = "SECRET_TOP_123"
	enablePluginForTest(t, h, "testplugin", map[string]any{"label": "LABEL_SITE"}, map[string]string{"token": secret})
	after := readWidgetsState(t, h, "plain-journal")
	for _, def := range after.Catalog {
		if def.ID == "plugin:testplugin:cards" && def.Unavailable != "" {
			t.Fatalf("enabled plugin widget still unavailable: %+v", def)
		}
	}
	marker := "<script>alert(1)</script>"
	saved := saveWidgets(t, h, "plain-journal", map[string]any{
		"sidebar": []any{
			map[string]any{"id": "w-author", "type": "author", "title": "About", "settings": map[string]any{"bio": "KEEP_WIDGET_BIO"}},
			pluginWidgetBody("w-cards", "ok", 0, 3, marker),
		},
		"post.after": []any{
			map[string]any{"id": "w-tags", "type": "tag-cloud", "title": "Tags", "settings": map[string]any{"limit": 5, "showCount": true}},
		},
	})
	if len(saved.Widgets["sidebar"]) != 2 {
		t.Fatalf("saved widgets: %+v", saved.Widgets)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if log := pluginStartedLog(t, data, "testplugin"); log != "" {
		t.Fatal("plugin started during setup or activation")
	}
	// Preview renders built-in widgets with live plugin widgets omitted and does not start a process.
	preview := editRequest(h, "GET", "/admin/theme-preview/plain-journal?path=/", nil)
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "KEEP_WIDGET_BIO") || strings.Contains(preview.Body.String(), "Card 1") {
		t.Fatalf("preview rendered plugin or failed: %d %s", preview.Code, preview.Body.String())
	}
	if log := pluginStartedLog(t, data, "testplugin"); log != "" {
		t.Fatal("plugin process started during preview")
	}
	// Live page renders validated cards, escaped by html/template.
	page := publicGet(a, "/")
	body := page.Body.String()
	if page.Code != 200 || !strings.Contains(body, "KEEP_WIDGET_BIO") || !strings.Contains(body, "Card 1 &lt;script&gt;alert(1)&lt;/script&gt;") ||
		!strings.Contains(body, "Card 3") || !strings.Contains(body, "https://example.org/item/1") || !strings.Contains(body, "https://example.org/img/1.png") ||
		!strings.Contains(body, "config=LABEL_SITE") || strings.Contains(body, "<script>alert(1)</script>") || strings.Contains(body, secret) {
		t.Fatalf("live plugin widget output unexpected: %d %s", page.Code, body)
	}
	if len(pluginStartedPIDs(t, data, "testplugin")) != 1 {
		t.Fatal("public render did not start the plugin once")
	}

	// Namespaced public API: typed input validation, output validation and isolation.
	code, cardsBody, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/cards?count=2&marker=API", nil)
	if code != 200 || len(cardsBody["items"].([]any)) != 2 || !strings.Contains(text, "Card 1 API") || !strings.Contains(text, "config=LABEL_SITE") {
		t.Fatalf("cards API: %d %s", code, text)
	}
	items := cardsBody["items"].([]any)
	firstItem := items[0].(map[string]any)
	for _, key := range []string{"title", "url", "image", "meta"} {
		if _, ok := firstItem[key]; !ok {
			t.Fatalf("cards item missing %s: %v", key, firstItem)
		}
	}
	if code, body, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/cards", nil); code != 200 || len(body["items"].([]any)) != 2 {
		t.Fatalf("default count: %d %s", code, text)
	}
	for _, query := range []string{"nope=1", "count=abc", "count=0", "count=1&count=2", "mode=nope", "count=10&delayMs=99999"} {
		if code, _, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/cards?"+query, nil); code != 400 {
			t.Fatalf("invalid query %q -> %d %s", query, code, text)
		}
	}
	if code, body, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json", nil); code != 200 || body["configValue"] != "LABEL_SITE" || body["hasSecret"] != true || strings.Contains(text, secret) {
		t.Fatalf("json API: %d %s", code, text)
	}
	for expected := 1; expected <= 2; expected++ {
		code, body, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil)
		if code != 200 || body["counter"] != float64(expected) {
			t.Fatalf("counter %d: %d %s", expected, code, text)
		}
	}
	for _, path := range []string{"/api/plugins/testplugin/nope", "/api/plugins/nope/cards", "/api/plugins/testplugin/admin"} {
		if code, _, _ := requestJSON(t, a, "GET", path, nil); code != 404 {
			t.Fatalf("%s returned %d", path, code)
		}
	}
	if code, _, _ := requestJSON(t, a, "GET", "/api/posts", nil); code != 200 {
		t.Fatal("core public API affected by plugin namespace")
	}
	// A second plugin keeps its own config, secret and data.
	installTestPlugin(t, data, "other-plugin", 1000)
	enablePluginForTest(t, h, "other-plugin", map[string]any{"label": "OTHER_LABEL"}, map[string]string{"token": "OTHER_SECRET_VALUE"})
	code, otherBody, otherText := requestJSON(t, a, "GET", "/api/plugins/other-plugin/json", nil)
	if code != 200 || otherBody["configValue"] != "OTHER_LABEL" || otherBody["secretLen"] != float64(len("OTHER_SECRET_VALUE")) || strings.Contains(otherText, "OTHER_SECRET_VALUE") {
		t.Fatalf("other plugin config isolation: %d %s", code, otherText)
	}
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/other-plugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(1) {
		t.Fatalf("other plugin data isolation: %d %v", code, body)
	}
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(3) {
		t.Fatalf("plugin storage shared across IDs: %d %v", code, body)
	}
	// Switching themes keeps plugin config, secrets, data and the shared composition.
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "paper-notes"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	paper := publicGet(a, "/")
	if paper.Code != 200 || !strings.Contains(paper.Body.String(), "Card 2") || !strings.Contains(paper.Body.String(), "paper-widget") {
		t.Fatalf("paper theme did not render plugin cards: %d %s", paper.Code, paper.Body.String())
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "default"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	view := pluginViewFor(t, h, "testplugin")
	if !view.Authorized || !view.Enabled || view.Values["label"] != "LABEL_SITE" || !view.SecretsSet["token"] || strings.Contains(statusJSON(view), secret) {
		t.Fatalf("theme switch changed plugin config: %+v", view)
	}
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(4) {
		t.Fatalf("theme switch lost plugin data: %d %v", code, body)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if page := publicGet(a, first.URL); page.Code != 200 || !strings.Contains(page.Body.String(), "Complete article body") {
		t.Fatal("article lost after theme switching")
	}

	// Disabled and removed plugins hide optional widgets while articles and admin stay available.
	pids := pluginStartedPIDs(t, data, "testplugin")
	updatePlugin(t, h, "testplugin", true, false, map[string]any{"label": "LABEL_SITE"}, nil, nil)
	waitProcessDead(t, pids[len(pids)-1])
	hidden := publicGet(a, "/")
	if hidden.Code != 200 || !strings.Contains(hidden.Body.String(), "KEEP_WIDGET_BIO") || strings.Contains(hidden.Body.String(), "Card 1") {
		t.Fatalf("disabled plugin widget not hidden cleanly: %d", hidden.Code)
	}
	disabledState := readWidgetsState(t, h, "plain-journal")
	if len(disabledState.Warnings) == 0 || !strings.Contains(strings.Join(disabledState.Warnings, "；"), "插件") {
		t.Fatalf("disabled plugin widget warning missing: %+v", disabledState.Warnings)
	}
	if code, _, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/cards", nil); code != 503 {
		t.Fatalf("disabled plugin API returned %d", code)
	}
	removeTestPlugin(t, data, "testplugin")
	removed := publicGet(a, "/")
	if removed.Code != 200 || !strings.Contains(removed.Body.String(), "KEEP_WIDGET_BIO") || strings.Contains(removed.Body.String(), "Card 1") {
		t.Fatalf("removed plugin broke public page: %d", removed.Code)
	}
	removedState := readWidgetsState(t, h, "plain-journal")
	if len(removedState.Warnings) == 0 || !strings.Contains(strings.Join(removedState.Warnings, "；"), "不可用") {
		t.Fatalf("removed plugin widget warning missing: %+v", removedState.Warnings)
	}
	if w := editRequest(h, "GET", "/admin/api/plugins", nil); w.Code != 200 || strings.Contains(w.Body.String(), `"id":"testplugin"`) {
		t.Fatalf("removed plugin still listed: %d %s", w.Code, w.Body.String())
	}
	if code, body, text := requestJSON(t, a, "GET", "/api/plugins/other-plugin/json", nil); code != 200 || body["configValue"] != "OTHER_LABEL" || !strings.Contains(text, "OTHER_LABEL") {
		t.Fatalf("other plugin affected by removed plugin: %d %s", code, text)
	}
	// The admin can remove the stale widget and save again.
	saveWidgets(t, h, "plain-journal", map[string]any{"sidebar": []any{
		map[string]any{"id": "w-author", "type": "author", "title": "About", "settings": map[string]any{"bio": "KEEP_WIDGET_BIO"}},
	}})
	clean := readWidgetsState(t, h, "plain-journal")
	if len(clean.Warnings) != 0 {
		t.Fatalf("stale widget warning remained: %+v", clean.Warnings)
	}
}

func TestPluginFailureInjectionIsolationAndLimits(t *testing.T) {
	a, _, data := publishFixture(t)
	installThemes(t, data)
	installTestPlugin(t, data, "testplugin", 500)
	h := testHandler(t, a)
	enablePluginForTest(t, h, "testplugin", map[string]any{"label": "FAIL_LABEL"}, map[string]string{"token": "FAIL_SECRET"})
	author := map[string]any{"id": "w-author", "type": "author", "title": "About", "settings": map[string]any{"bio": "KEEP_BODY_WIDGET"}}
	sidebar := func(plugin map[string]any) map[string]any {
		return map[string]any{"sidebar": []any{author, plugin}}
	}
	saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", "ok", 0, 1, "OK")))
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	publishForTest(t, a, "first.md", nil)
	baseline := publicGet(a, "/")
	if baseline.Code != 200 || !strings.Contains(baseline.Body.String(), "Card 1 OK") || !strings.Contains(baseline.Body.String(), "KEEP_BODY_WIDGET") {
		t.Fatalf("baseline page: %d", baseline.Code)
	}
	failures := []struct {
		mode   string
		delay  int
		killed bool
	}{
		{"crash", 0, true},
		{"sleep", 2000, true},
		{"invalid", 0, false},
		{"malformed", 0, true},
		{"oversize", 0, true},
		{"wrongid", 0, true},
	}
	for _, tc := range failures {
		saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", tc.mode, tc.delay, 1, "OK")))
		beforePIDs := len(pluginStartedPIDs(t, data, "testplugin"))
		start := time.Now()
		page := publicGet(a, "/")
		elapsed := time.Since(start)
		if page.Code != 200 || !strings.Contains(page.Body.String(), "KEEP_BODY_WIDGET") || strings.Contains(page.Body.String(), "Card 1") {
			t.Fatalf("%s: widget not isolated: %d", tc.mode, page.Code)
		}
		if tc.mode == "sleep" && elapsed > 1500*time.Millisecond {
			t.Fatalf("timeout not enforced: %v", elapsed)
		}
		if w := editRequest(h, "GET", "/admin/api/plugins", nil); w.Code != 200 {
			t.Fatalf("%s: admin plugins unavailable: %d", tc.mode, w.Code)
		}
		if w := editRequest(h, "GET", "/admin/api/widgets?theme=plain-journal", nil); w.Code != 200 {
			t.Fatalf("%s: admin widgets unavailable: %d", tc.mode, w.Code)
		}
		if tc.mode == "sleep" {
			pids := pluginStartedPIDs(t, data, "testplugin")
			waitProcessDead(t, pids[len(pids)-1])
		}
		if code, _, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode="+tc.mode+"&delayMs=2000", nil); code != 503 || !strings.Contains(text, "error") {
			t.Fatalf("%s API: %d %s", tc.mode, code, text)
		}
		// Recovery: after the failure the next page request respawns and renders.
		saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", "ok", 0, 1, "OK")))
		recovered := publicGet(a, "/")
		if recovered.Code != 200 || !strings.Contains(recovered.Body.String(), "Card 1 OK") {
			t.Fatalf("%s: did not recover: %d", tc.mode, recovered.Code)
		}
		afterPIDs := len(pluginStartedPIDs(t, data, "testplugin"))
		if tc.killed && afterPIDs <= beforePIDs {
			t.Fatalf("%s: expected a fresh process, starts before=%d after=%d", tc.mode, beforePIDs, afterPIDs)
		}
		if !tc.killed && afterPIDs != beforePIDs {
			t.Fatalf("%s: valid RPC error should keep the process, starts before=%d after=%d", tc.mode, beforePIDs, afterPIDs)
		}
	}
	// Memory limit kills a runaway plugin; the page still renders and recovers.
	if runtime.GOOS == "linux" {
		saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", "memory", 0, 1, "OK")))
		start := time.Now()
		page := publicGet(a, "/")
		if page.Code != 200 || !strings.Contains(page.Body.String(), "KEEP_BODY_WIDGET") || strings.Contains(page.Body.String(), "Card 1") || time.Since(start) > 1500*time.Millisecond {
			t.Fatalf("memory failure isolation: %d %v", page.Code, time.Since(start))
		}
		if code, _, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=memory", nil); code != 503 {
			t.Fatalf("memory hog API returned %d", code)
		}
		saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", "ok", 0, 1, "OK")))
		if page := publicGet(a, "/"); page.Code != 200 || !strings.Contains(page.Body.String(), "Card 1 OK") {
			t.Fatal("did not recover after memory limit")
		}
	}
	// Oversized output lists are rejected even though each field is valid.
	saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", "ok", 0, 55, "MANY")))
	if page := publicGet(a, "/"); page.Code != 200 || !strings.Contains(page.Body.String(), "KEEP_BODY_WIDGET") || strings.Contains(page.Body.String(), "Card 1") {
		t.Fatalf("oversized cards output not rejected: %d", page.Code)
	}
	if code, _, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/cards?count=55", nil); code != 503 {
		t.Fatalf("oversized cards API returned %d", code)
	}
	saveWidgets(t, h, "plain-journal", sidebar(pluginWidgetBody("w-plugin", "ok", 0, 1, "OK")))
	// Concurrent API calls are serialized per plugin process (no overlapping calls).
	var wg sync.WaitGroup
	results := make(chan string, 3)
	codes := make(chan int, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=overlap&delayMs=100&marker=parallel", nil)
			codes <- code
			results <- text
		}()
	}
	wg.Wait()
	close(codes)
	close(results)
	for code := range codes {
		if code != 200 {
			t.Fatalf("concurrent call returned %d", code)
		}
	}
	for text := range results {
		if !strings.Contains(text, `"overlap":false`) {
			t.Fatalf("plugin calls overlapped: %s", text)
		}
	}
	// Storage write errors are reported explicitly and never corrupt previous data.
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(1) {
		t.Fatalf("counter seed: %d %v", code, body)
	}
	if code, _, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=storage_error", nil); code != 503 || !strings.Contains(text, "error") {
		t.Fatalf("storage limit error: %d %s", code, text)
	}
	if list := pluginList(t, h); list.Plugins[0].LastError == "" {
		t.Fatal("plugin failure was not visible in admin status")
	}
	if os.Geteuid() != 0 {
		dataDir := filepath.Join(pluginStoreDir(t, data), "plugins", "testplugin")
		if err := os.Chmod(dataDir, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dataDir, 0700) })
		if code, _, text := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 503 || !strings.Contains(text, "error") {
			t.Fatalf("storage write failure not explicit: %d %s", code, text)
		}
		if err := os.Chmod(dataDir, 0700); err != nil {
			t.Fatal(err)
		}
		if page := publicGet(a, "/"); page.Code != 200 {
			t.Fatal("public page affected by storage write failure")
		}
		if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(2) {
			t.Fatalf("data lost after failed write: %d %v", code, body)
		}
	}
	if w := editRequest(h, "GET", "/admin/api/vault", nil); w.Code != 200 {
		t.Fatal("admin inaccessible after failures")
	}
}

func TestPluginEventsPersistenceAndThemeSwitch(t *testing.T) {
	a, dir, data := publishFixture(t)
	installThemes(t, data)
	installTestPlugin(t, data, "testplugin", 1000)
	h := testHandler(t, a)
	recorder := &eventRecorder{}
	a.events.Subscribe(recorder)
	enablePluginForTest(t, h, "testplugin", map[string]any{"label": "EVENTS_LABEL"}, map[string]string{"token": "EVENTS_SECRET"})
	saveWidgets(t, h, "plain-journal", map[string]any{"sidebar": []any{
		pluginWidgetBody("w-cards", "ok", 0, 1, "THEME_CARD"),
	}})
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	eventsCount := func() map[string]float64 {
		code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/stats", nil)
		if code != 200 {
			return nil
		}
		result := map[string]float64{}
		if events, ok := body["events"].(map[string]any); ok {
			for key, value := range events {
				if number, ok := value.(float64); ok {
					result[key] = number
				}
			}
		}
		return result
	}
	baseline := len(recorder.snapshot())
	publishForTest(t, a, "first.md", nil)
	publishedEvent := recorder.since(baseline)
	if len(publishedEvent) != 1 || publishedEvent[0].Type != "post.published" {
		t.Fatalf("publish event not emitted: %+v", publishedEvent)
	}
	waitFor(t, 3*time.Second, func() bool { return eventsCount()["post.published"] == 1 })
	if a.events.Publish(publishedEvent[0]) {
		t.Fatal("duplicate event accepted by dispatcher")
	}
	time.Sleep(150 * time.Millisecond)
	if counts := eventsCount(); counts["post.published"] != 1 {
		t.Fatalf("duplicate delivery changed plugin data: %v", counts)
	}
	// Updating and unpublishing also produce committed events delivered asynchronously.
	raw, err := os.ReadFile(filepath.Join(dir, "first.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte(strings.Replace(string(raw), "Complete article body.", "UPDATED_BODY_FOR_EVENT", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "POST", "/admin/api/publications/refresh", nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitFor(t, 3*time.Second, func() bool { return eventsCount()["post.updated"] == 1 })
	if w := editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": false}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	waitFor(t, 3*time.Second, func() bool { return eventsCount()["post.unpublished"] == 1 })

	// Plugin config, secret and data survive theme switches; both example themes render the same cards.
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(1) {
		t.Fatalf("counter before theme switch: %d %v", code, body)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "paper-notes"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if page := publicGet(a, "/"); page.Code != 200 || !strings.Contains(page.Body.String(), "THEME_CARD") {
		t.Fatalf("paper theme missing plugin cards: %d", page.Code)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "default"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	view := pluginViewFor(t, h, "testplugin")
	if !view.Authorized || !view.Enabled || view.Values["label"] != "EVENTS_LABEL" || !view.SecretsSet["token"] || strings.Contains(statusJSON(view), "EVENTS_SECRET") {
		t.Fatalf("theme switch changed plugin config: %+v", view)
	}
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/testplugin/json?mode=counter", nil); code != 200 || body["counter"] != float64(2) {
		t.Fatalf("counter after theme switch: %d %v", code, body)
	}
	if counts := eventsCount(); counts["post.published"] != 1 || counts["post.unpublished"] != 1 {
		t.Fatalf("event data lost after theme switch: %v", counts)
	}

	// A crashing event handler must not fail publication or block admin.
	updatePlugin(t, h, "testplugin", true, true, map[string]any{"label": "EVENTS_LABEL", "eventMode": "crash"}, nil, nil)
	if page := publicGet(a, "/"); page.Code != 200 || !strings.Contains(page.Body.String(), "THEME_CARD") {
		t.Fatal("plugin cards unavailable after config save")
	}
	if republished := publishForTest(t, a, "first.md", nil); !republished.Enabled {
		t.Fatal("publish with crashing event handler failed")
	}
	time.Sleep(300 * time.Millisecond)
	if page := publicGet(a, "/"); page.Code != 200 {
		t.Fatal("public page unavailable after event handler crash")
	}
	if w := editRequest(h, "GET", "/admin/api/plugins", nil); w.Code != 200 {
		t.Fatal("admin unavailable after event handler crash")
	}
	// The crashing event was not recorded; stats still read existing data via a fresh process.
	if counts := eventsCount(); counts["post.published"] != 1 {
		t.Fatalf("crashing event handler produced a count: %v", counts)
	}
	// Event handler storage failure is isolated from the publish request too.
	if os.Geteuid() != 0 {
		dataDir := filepath.Join(pluginStoreDir(t, data), "plugins", "testplugin")
		updatePlugin(t, h, "testplugin", true, true, map[string]any{"label": "EVENTS_LABEL", "eventMode": "ok"}, nil, nil)
		if err := os.WriteFile(filepath.Join(dir, "second.md"), []byte("# Second\n\nSecond body."), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dataDir, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dataDir, 0700) })
		// Publication writes to the main store (still writable); event storage fails.
		second := publishForTest(t, a, "second.md", nil)
		if second.Enabled != true {
			t.Fatal("second article not published")
		}
		time.Sleep(300 * time.Millisecond)
		if err := os.Chmod(dataDir, 0700); err != nil {
			t.Fatal(err)
		}
		if page := publicGet(a, "/"); page.Code != 200 {
			t.Fatal("public page unavailable after event storage failure")
		}
		if w := editRequest(h, "GET", "/admin/api/plugins", nil); w.Code != 200 {
			t.Fatal("admin unavailable after event storage failure")
		}
		if counts := eventsCount(); counts["post.published"] != 1 {
			t.Fatalf("failed event storage still changed counts: %v", counts)
		}
	}
}

func TestExamplePlaylistPluginEndToEnd(t *testing.T) {
	a, _, data := publishFixture(t)
	installThemes(t, data)
	h := testHandler(t, a)
	pluginDir := filepath.Join(data, "plugins", "local-playlist")
	if err := os.MkdirAll(pluginDir, 0700); err != nil {
		t.Fatal(err)
	}
	manifestRaw, err := os.ReadFile("../../examples/plugins/local-playlist/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), manifestRaw, 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(pluginDir, "local-playlist")
	build := exec.CommandContext(context.Background(), "go", "build", "-o", binary, "../../examples/plugins/local-playlist")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build example plugin: %v %s", err, output)
	}
	var requests atomic.Int32
	var authOK atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer EXAMPLE_PLAYLIST_TOKEN" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		authOK.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[
			{"title":"晨间歌单","url":"https://example.org/playlists/morning","image":"https://example.org/covers/morning.jpg","meta":"12 首"},
			{"title":"雨夜电台","url":"https://example.org/playlists/rain","image":"https://example.org/covers/rain.jpg","meta":"8 首"},
			{"title":"手工小镇","url":"https://example.org/anime/town","image":"https://example.org/covers/town.jpg","meta":"第 4 集"}
		]}`))
	}))
	defer server.Close()
	enablePluginForTest(t, h, "local-playlist", map[string]any{"source": server.URL}, map[string]string{"token": "EXAMPLE_PLAYLIST_TOKEN"})
	code, body, text := requestJSON(t, a, "GET", "/api/plugins/local-playlist/playlist?limit=2", nil)
	if code != 200 || len(body["items"].([]any)) != 2 || !strings.Contains(text, "晨间歌单") || !strings.Contains(text, "雨夜电台") || strings.Contains(text, "手工小镇") {
		t.Fatalf("example playlist API: %d %s", code, text)
	}
	if !authOK.Load() || requests.Load() != 1 {
		t.Fatalf("example plugin did not use configured secret: ok=%v requests=%d", authOK.Load(), requests.Load())
	}
	code, body, _ = requestJSON(t, a, "GET", "/api/plugins/local-playlist/playlist", nil)
	if code != 200 || len(body["items"].([]any)) != 3 {
		t.Fatalf("example default limit: %d %v", code, body)
	}
	if code, body, _ := requestJSON(t, a, "GET", "/api/plugins/local-playlist/stats", nil); code != 200 || body["published"] != float64(0) {
		t.Fatalf("example stats initial: %d %v", code, body)
	}
	// Widget rendering through the shared composition.
	saveWidgets(t, h, "plain-journal", map[string]any{"sidebar": []any{
		map[string]any{"id": "w-playlist", "type": "plugin:local-playlist:playlist.read", "title": "歌单", "settings": map[string]any{"limit": 3}},
	}})
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	page := publicGet(a, "/")
	if page.Code != 200 || !strings.Contains(page.Body.String(), "晨间歌单") || !strings.Contains(page.Body.String(), "雨夜电台") || strings.Contains(page.Body.String(), "EXAMPLE_PLAYLIST_TOKEN") {
		t.Fatalf("example plugin widget: %d %s", page.Code, page.Body.String())
	}
	// Event counting persists in site-scoped plugin data.
	publishForTest(t, a, "first.md", nil)
	waitFor(t, 3*time.Second, func() bool {
		code, body, _ := requestJSON(t, a, "GET", "/api/plugins/local-playlist/stats", nil)
		return code == 200 && body["published"] == float64(1)
	})
	// Omitting secrets keeps the stored token; missing source yields a clean 503.
	updatePlugin(t, h, "local-playlist", true, true, map[string]any{"source": ""}, nil, nil)
	if code, _, _ := requestJSON(t, a, "GET", "/api/plugins/local-playlist/playlist", nil); code != 503 {
		t.Fatalf("missing source returned %d", code)
	}
	updatePlugin(t, h, "local-playlist", true, true, map[string]any{"source": server.URL}, nil, nil)
	if code, _, text := requestJSON(t, a, "GET", "/api/plugins/local-playlist/playlist?limit=1", nil); code != 200 || !strings.Contains(text, "晨间歌单") {
		t.Fatalf("secret lost after config update: %d %s", code, text)
	}
}
