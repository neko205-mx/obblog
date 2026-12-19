package web

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"obblog/internal/publication"
)

type themeResource struct {
	Type  string   `json:"type"`
	Path  string   `json:"path"`
	Views []string `json:"views,omitempty"`
}

var themeMediaTypes = map[string]string{".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".mp4": "video/mp4", ".webm": "video/webm"}

type themeBundle struct {
	resources     []themeResource
	modules       map[string][]byte
	digest        string
	publicOptions []string
}

// Read the exact module bytes covered by the approval. Never re-open a path
// between checking its hash and serving the response.
func (a *App) loadBundle(root *os.Root, t *publicTheme, m themeManifest, manifest []byte) error {
	if len(m.Resources) > 32 || len(m.PublicOptions) > 128 {
		return errors.New("主题资源或公开配置过多")
	}
	b := themeBundle{resources: m.Resources, modules: map[string][]byte{}, publicOptions: m.PublicOptions}
	for i, key := range m.PublicOptions {
		if _, ok := t.options[key]; !ok || slices.Contains(m.PublicOptions[:i], key) {
			return fmt.Errorf("公开选项不存在或重复：%s", key)
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%x", t.info.ID, sha256.Sum256(manifest))
	total := 0
	seen := map[string]bool{}
	for _, res := range m.Resources {
		if !validAssetPath(res.Path) || seen[res.Path] || res.Views != nil && len(res.Views) == 0 {
			return fmt.Errorf("无效或重复的主题资源：%q", res.Path)
		}
		seen[res.Path] = true
		for i, v := range res.Views {
			if (!slices.Contains(themeViews, v) && !slices.Contains(optionalThemeViews, v)) || slices.Contains(res.Views[:i], v) {
				return fmt.Errorf("无效或重复的资源视图：%q", v)
			}
		}
		name := "assets/" + res.Path
		ext := path.Ext(name)
		switch res.Type {
		case "module":
			if ext != ".mjs" {
				return errors.New("模块文件必须使用 .mjs")
			}
			raw, err := readThemeFile(root, name, 512<<10)
			total += len(raw)
			if err != nil || len(bytes.TrimSpace(raw)) == 0 || !utf8.Valid(raw) || total > 2<<20 {
				return fmt.Errorf("模块 %s 无效、不可读取或超过大小限制", res.Path)
			}
			b.modules[res.Path] = raw
			t.info.Modules = append(t.info.Modules, res.Path)
			fmt.Fprintf(h, "\x00%s\x00%x", res.Path, sha256.Sum256(raw))
			continue
		case "style":
			if ext != ".css" {
				return errors.New("样式文件必须使用 .css")
			}
		case "media":
			if themeMediaTypes[ext] == "" {
				return errors.New("不支持的本地媒体格式")
			}
		default:
			return fmt.Errorf("不支持的资源类型：%q", res.Type)
		}
		f, err := openThemeFile(root, name)
		if err != nil {
			return fmt.Errorf("无法读取主题资源 %q", res.Path)
		}
		f.Close()
	}
	b.digest = hex.EncodeToString(h.Sum(nil))
	t.bundle = b
	if len(b.modules) > 0 && a.publications != nil {
		enabled, revision, err := a.publications.ScriptState(t.info.ID, b.digest)
		if err != nil {
			return err
		}
		t.info.ScriptsEnabled = enabled
		t.info.ScriptRevision = revision
	}
	return nil
}

func (a *App) setThemeScripts(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	var in struct {
		Enabled  *bool  `json:"enabled"`
		Revision string `json:"revision"`
	}
	if !decodeSettingsJSON(w, r, &raw, 2048, "无效的主题脚本授权") {
		return
	}
	if decodeThemeJSON(raw, &in) != nil || in.Enabled == nil || in.Revision == "" {
		fail(w, 400, "必须明确指定授权状态和修订号")
		return
	}
	if *in.Enabled && a.origins.public == "" {
		fail(w, 403, "未分离公开和管理主机，脚本不可用")
		return
	}
	t, err := a.loadPublicTheme(r.PathValue("id"))
	if err != nil || len(t.bundle.modules) == 0 {
		fail(w, 400, "当前主题没有可用的模块声明")
		return
	}
	if *in.Enabled {
		if err = t.validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	err = a.publications.SetScripts(t.info.ID, t.bundle.digest, in.Revision, *in.Enabled)
	switch {
	case errors.Is(err, publication.ErrScriptConflict):
		fail(w, 409, err.Error())
	case err != nil:
		fail(w, 500, "脚本授权保存失败")
	default:
		a.themeStatus(w, r)
	}
}

func (a *App) serveModule(w http.ResponseWriter, r *http.Request) {
	if !readerRequest(r) {
		http.NotFound(w, r)
		return
	}
	t, err := a.loadPublicTheme(r.PathValue("id"))
	raw, found := t.bundle.modules[r.PathValue("file")]
	if err != nil || !t.info.ScriptsEnabled || t.bundle.digest != r.PathValue("digest") || !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	http.ServeContent(w, r, "module.mjs", time.Time{}, bytes.NewReader(raw))
}

func (a *App) serveThemeMedia(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("file")
	t, err := a.loadPublicTheme(id)
	if err != nil || !slices.ContainsFunc(t.bundle.resources, func(res themeResource) bool { return res.Type == "media" && res.Path == name }) {
		http.NotFound(w, r)
		return
	}
	root, err := a.openTheme(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := openThemeFile(root, "assets/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", themeMediaTypes[path.Ext(name)])
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, name, time.Time{}, f)
}

func (a *App) interactivePreview(w http.ResponseWriter, r *http.Request) {
	if !readerRequest(r) {
		http.NotFound(w, r)
		return
	}
	a.previewTheme(w, r)
}

func previewTarget(r *http.Request) (*url.URL, error) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || (len(params) != 0 && (len(params) != 1 || len(params["path"]) != 1)) {
		return nil, errors.New("无效的预览参数")
	}
	target := params.Get("path")
	if target == "" {
		target = "/"
	}
	u, err := url.ParseRequestURI(target)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawPath != "" || strings.HasPrefix(target, "//") || strings.Contains(target, "#") {
		return nil, nil
	}
	return u, nil
}

func (t publicTheme) mediaFor(view string) map[string]string {
	media := map[string]string{}
	for _, res := range t.bundle.resources {
		if res.Type == "media" && (len(res.Views) == 0 || slices.Contains(res.Views, view)) {
			media[res.Path] = "/theme-media/" + t.info.ID + "/" + res.Path
		}
	}
	return media
}

// No settings, author data or URLs are inferred from the administrator. Only
// manifest-allowlisted, already projected option values reach the browser.
func (t publicTheme) enhance(w http.ResponseWriter, body []byte, view string, preview bool) []byte {
	if len(t.bundle.resources) == 0 {
		return body
	}
	var head strings.Builder
	var modules []string
	prefix := "/theme-modules/" + t.info.ID + "/" + t.bundle.digest + "/"
	for _, res := range t.bundle.resources {
		if len(res.Views) > 0 && !slices.Contains(res.Views, view) {
			continue
		}
		switch res.Type {
		case "style":
			fmt.Fprintf(&head, `<link rel="stylesheet" href="/theme-assets/%s/%s">`, t.info.ID, res.Path)
		case "module":
			modules = append(modules, prefix+res.Path)
		}
	}
	if len(modules) > 0 && t.readerOrigin != "" && t.info.ScriptsEnabled {
		options := map[string]any{}
		for _, k := range t.bundle.publicOptions {
			options[k] = t.options[k]
		}
		config, err := json.Marshal(map[string]any{"theme": t.info.ID, "revision": t.bundle.digest, "view": view, "preview": preview, "modules": modules, "options": options, "media": t.mediaFor(view)})
		if err != nil {
			return body
		}
		nonce := rand.Text()
		// A fresh nonce admits only the built-in bootstrap. Imports can only come
		// from the exact approved bundle on this origin, not another theme or a CDN.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"' "+t.readerOrigin+prefix+"; script-src-attr 'none'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; media-src 'self' https:; connect-src 'self'; worker-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		fmt.Fprintf(&head, `<script type="module" nonce="%s" id="ob-theme-client" src="/theme-client.mjs" data-config="%s"></script>`, nonce, html.EscapeString(string(config)))
	}
	if head.Len() == 0 {
		return body
	}
	if i := bytes.Index(body, []byte("</head>")); i >= 0 {
		return bytes.Join([][]byte{body[:i], []byte(head.String()), body[i:]}, nil)
	}
	return append(body, head.String()...)
}
