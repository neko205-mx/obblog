package web

import (
	"bytes"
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
)

type themeResource struct {
	Type  string   `json:"type"`
	Path  string   `json:"path"`
	Views []string `json:"views,omitempty"`
}

var themeMediaTypes = map[string]string{".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".wav": "audio/wav", ".m4a": "audio/mp4", ".mp4": "video/mp4", ".webm": "video/webm"}

// Resource declarations describe which entry points to load, not permissions.
func (t *publicTheme) loadResources(root *os.Root, m themeManifest) error {
	if len(m.Resources) > 32 {
		return errors.New("主题资源过多")
	}
	for i, key := range m.PublicOptions {
		if _, ok := t.options[key]; !ok || slices.Contains(m.PublicOptions[:i], key) {
			return fmt.Errorf("公开选项不存在或重复：%s", key)
		}
	}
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
	t.resources = m.Resources
	t.publicOptions = m.PublicOptions
	return nil
}

func (a *App) serveThemeMedia(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("file")
	t, err := a.loadPublicTheme(id)
	if err != nil || !slices.ContainsFunc(t.resources, func(res themeResource) bool { return res.Type == "media" && res.Path == name }) {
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
	for _, res := range t.resources {
		if res.Type == "media" && (len(res.Views) == 0 || slices.Contains(res.Views, view)) {
			media[res.Path] = "/theme-media/" + t.info.ID + "/" + res.Path
		}
	}
	return media
}

// No settings, author data or URLs are inferred from the administrator. Only
// manifest-allowlisted, already projected option values reach the browser.
func (t publicTheme) enhance(body []byte, view string, preview bool) []byte {
	if len(t.resources) == 0 {
		return body
	}
	var head strings.Builder
	var modules []string
	prefix := "/theme-assets/" + t.info.ID + "/"
	for _, res := range t.resources {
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
	if len(modules) > 0 {
		options := map[string]any{}
		for _, k := range t.publicOptions {
			options[k] = t.options[k]
		}
		config, err := json.Marshal(map[string]any{"theme": t.info.ID, "revision": t.info.Version, "view": view, "preview": preview, "modules": modules, "options": options, "media": t.mediaFor(view)})
		if err != nil {
			return body
		}
		fmt.Fprintf(&head, `<script type="module" id="ob-theme-client" src="/theme-client.mjs" data-config="%s"></script>`, html.EscapeString(string(config)))
	}
	if head.Len() == 0 {
		return body
	}
	if i := bytes.Index(body, []byte("</head>")); i >= 0 {
		return bytes.Join([][]byte{body[:i], []byte(head.String()), body[i:]}, nil)
	}
	return append(body, head.String()...)
}
