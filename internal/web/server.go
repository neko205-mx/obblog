package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"obblog/internal/config"
	"obblog/internal/events"
	"obblog/internal/gitsync"
	"obblog/internal/graph"
	"obblog/internal/markdown"
	"obblog/internal/publication"
	"obblog/internal/updater"
	"obblog/internal/vault"
	"obblog/internal/version"
)

//go:embed static/*
var assets embed.FS

type App struct {
	vault              *vault.Vault
	testMode           bool
	auth               authentication
	git                *gitsync.Service
	publications       *publication.Store
	events             *events.Dispatcher
	searchIndex        publicSearchIndex
	themeCache         themeCache
	updates            *updater.Checker
	installMu          sync.Mutex
	installing         bool
	dataDir            string
	opMu               sync.RWMutex
	pluginMu           sync.Mutex
	pluginClients      map[string]*pluginClientHandle
	pluginErrors       map[string]string
	pluginEvents       *pluginEventWorker
	pluginRenderBudget time.Duration
	widgetErrors       map[string]string
}

// Authentication and public copies are independent of a mounted vault so
// the operator can still sign in and repair a missing checkout.
func newApp(c *config.Config, data string) *App {
	app := &App{
		dataDir:            data,
		events:             events.NewDispatcher(),
		updates:            updater.NewChecker(""),
		pluginClients:      map[string]*pluginClientHandle{},
		pluginErrors:       map[string]string{},
		pluginRenderBudget: defaultPluginRenderBudget,
		widgetErrors:       map[string]string{},
		auth:               authentication{passwordHash: c.PasswordHash, secure: c.SecureCookie, sessions: make(map[[32]byte]time.Time)},
	}
	app.startPluginEvents()
	return app
}

func (a *App) openVault(c *config.Config) error {
	v, err := vault.Open(c.Vault)
	if err != nil {
		return err
	}
	repository, err := gitsync.IsRepositoryRoot(v.Path)
	if err == nil && c.Git && !repository {
		err = errors.New("已配置的 Git 仓库不可用")
	}
	if err == nil && repository {
		a.git, err = gitsync.OpenWithCredentials(v.Path, c.Credentials)
	}
	if err != nil {
		v.Close()
		return err
	}
	a.vault = v
	return nil
}

func (a *App) Close() error {
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.stopPluginEvents()
	a.closePluginClients()
	if a.vault == nil {
		return nil
	}
	return a.vault.Close()
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	private := http.NewServeMux()
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin/", 303) })
	mux.HandleFunc("GET /admin/login", func(w http.ResponseWriter, r *http.Request) { a.static(w, r, "login.html") })
	mux.HandleFunc("GET /admin/login.js", func(w http.ResponseWriter, r *http.Request) { a.static(w, r, "login.js") })
	mux.HandleFunc("GET /admin/entry.css", func(w http.ResponseWriter, r *http.Request) { a.static(w, r, "entry.css") })
	mux.HandleFunc("POST /admin/api/login", a.login)
	a.themeRoutes(mux)
	a.settingsRoutes(mux)
	a.gitLogRoutes(mux)
	private.HandleFunc("POST /api/logout", a.logout)
	private.HandleFunc("GET /api/git", a.gitStatus)
	private.HandleFunc("POST /api/git/pull", a.gitPull)
	private.HandleFunc("POST /api/git/push", a.gitPush)
	private.HandleFunc("GET /api/publication", a.publicationStatus)
	private.HandleFunc("PUT /api/publication", a.setPublication)
	private.HandleFunc("PATCH /api/publication", a.changePublicationDate)
	private.HandleFunc("GET /api/publications", a.listPublications)
	private.HandleFunc("POST /api/publications/batch", a.batchPublications)
	private.HandleFunc("POST /api/publications/refresh", a.refreshPublications)
	private.HandleFunc("POST /api/import/typecho/preview", a.previewTypechoImport)
	private.HandleFunc("POST /api/import/typecho/apply", a.applyTypechoImport)
	private.HandleFunc("GET /api/blog", a.blogSettings)
	private.HandleFunc("POST /api/blog", a.saveBlogSettings)
	private.HandleFunc("GET /api/site-media", a.listSiteMedia)
	private.HandleFunc("POST /api/site-media", a.uploadSiteMedia)
	private.HandleFunc("GET /api/menus", a.menuSettings)
	private.HandleFunc("PUT /api/menus", a.menuSettings)
	private.HandleFunc("GET /api/widgets", a.widgetSettings)
	private.HandleFunc("PUT /api/widgets", a.widgetSettings)
	private.HandleFunc("GET /api/plugins", a.pluginSettings)
	private.HandleFunc("PUT /api/plugins/{id}", a.pluginSettings)
	private.HandleFunc("GET /api/themes", a.themeStatus)
	private.HandleFunc("POST /api/themes", a.activateTheme)
	private.HandleFunc("GET /api/themes/{id}/settings", a.themeSettings)
	private.HandleFunc("PUT /api/themes/{id}/settings", a.themeSettings)
	private.HandleFunc("GET /theme-preview/{id}", a.previewTheme)
	private.HandleFunc("POST /theme-preview/{id}", a.previewTheme)
	private.HandleFunc("GET /api/pages", a.listStandalonePages)
	private.HandleFunc("POST /api/pages", a.createStandalonePage)
	private.HandleFunc("POST /api/pages/preview", a.previewStandalonePage)
	private.HandleFunc("GET /api/pages/{slug}", a.getStandalonePage)
	private.HandleFunc("PUT /api/pages/{slug}", a.updateStandalonePage)
	private.HandleFunc("DELETE /api/pages/{slug}", a.deleteStandalonePage)
	private.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) { respond(w, version.Current()) })
	private.HandleFunc("GET /api/update", a.updateStatus)
	private.HandleFunc("POST /api/update/install", a.updateInstall)
	private.HandleFunc("POST /api/update/restart", a.updateRestart)
	private.HandleFunc("GET /api/preferences", a.preferences)
	private.HandleFunc("POST /api/preferences", a.preferences)
	// Strip only the admin prefix; no private route is registered at the public root.
	mux.Handle("/admin/", a.gate(http.StripPrefix("/admin", private)))
	private.HandleFunc("GET /api/vault", a.tree)
	private.HandleFunc("GET /api/note", a.note)
	private.HandleFunc("PUT /api/note", a.saveNote)
	private.HandleFunc("POST /api/note", a.saveNote)
	private.HandleFunc("POST /api/preview", a.preview)
	private.HandleFunc("GET /api/asset", a.asset)
	private.HandleFunc("POST /api/asset", a.uploadImage)
	private.HandleFunc("GET /api/graph", a.graph)
	private.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		if name != "index.html" && name != "app.js" && name != "style.css" && name != "graph.js" && name != "graph-model.mjs" && name != "attachments.mjs" && name != "force.js" {
			http.NotFound(w, r)
			return
		}
		a.static(w, r, name)
	})
	a.publicRoutes(mux)
	return protect(mux)
}

// The same authenticated page serves both the workbench and setup recovery.
func (a *App) settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/palette.css", func(w http.ResponseWriter, r *http.Request) {
		a.static(w, r, "admin-palette.css")
	})
	mux.Handle("GET /admin/settings", a.gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.static(w, r, "settings.html")
	})))
	for _, file := range []string{"settings.js", "settings.css", "blog-model.mjs", "theme-settings.mjs", "widgets.mjs", "plugins.mjs", "menus.mjs", "site-media.mjs", "pages.js", "editor.js", "editor-model.mjs"} {
		mux.HandleFunc("GET /admin/"+file, func(w http.ResponseWriter, r *http.Request) {
			if !a.authenticated(r) {
				fail(w, http.StatusUnauthorized, "请先登录后台")
				return
			}
			a.static(w, r, file)
		})
	}
}

// Installed themes and the workbench use the same browser policy.
const siteCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; media-src 'self' https:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

func protect(next http.Handler) http.Handler {
	crossOrigin := http.NewCrossOriginProtection()
	crossOrigin.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusForbidden, "不允许跨站写入请求")
	}))
	protected := crossOrigin.Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/admin") || strings.HasPrefix(r.URL.Path, "/install") {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		}
		// The public blog injects one <style> block carrying the saved accent, so
		// style-src has to allow inline stylesheets. Scripts stay restricted to
		// 'self' and no script nonce or 'unsafe-inline' is granted.
		w.Header().Set("Content-Security-Policy", siteCSP)
		protected.ServeHTTP(w, r)
	})
}

// static serves an embedded asset.
func (a *App) static(w http.ResponseWriter, r *http.Request, name string) {
	data, err := assets.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	w.Write(data)
}

func (a *App) gitStatus(w http.ResponseWriter, r *http.Request) {
	if a.git == nil {
		message := "当前使用本地目录模式"
		respond(w, gitsync.Status{State: "disabled", Message: message})
		return
	}
	respond(w, a.git.Status(r.Context()))
}
func (a *App) gitPull(w http.ResponseWriter, r *http.Request) { a.gitAction(w, r, false) }
func (a *App) gitPush(w http.ResponseWriter, r *http.Request) { a.gitAction(w, r, true) }
func (a *App) gitAction(w http.ResponseWriter, r *http.Request, push bool) {
	if a.git == nil {
		fail(w, 409, "Git 同步未启用")
		return
	}
	st, err := a.git.Sync(r.Context(), push)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	var warning string
	if !st.CanWrite {
		warning = "Git 操作已完成，但未确认工作区与远端一致，未更新公开副本：" + st.Message
	} else if changes, err := a.updatePublications(r.Context(), st.Head, nil); err != nil {
		log.Printf("refresh publications after sync: %v", err)
		warning = "Git 同步已完成，公开副本更新失败，请重试更新公开副本"
	} else {
		a.emitArticleChanges(changes)
	}
	respond(w, struct {
		gitsync.Status
		Warning string `json:"warning,omitempty"`
	}{st, warning})
}

func respond(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("encode response: %v", err)
	}
}

func fail(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func (a *App) snapshot(w http.ResponseWriter) *vault.Snapshot {
	s, err := a.vault.Scan()
	if err != nil {
		log.Printf("scan vault: %v", err)
		fail(w, http.StatusInternalServerError, "无法读取笔记目录，请检查服务端日志")
		return nil
	}
	return s
}

func (a *App) tree(w http.ResponseWriter, r *http.Request) {
	if s := a.snapshot(w); s != nil {
		respond(w, struct {
			*vault.Snapshot
			SaveMode string `json:"saveMode"`
			TestMode bool   `json:"testMode"`
		}{s, a.saveMode(), a.testMode})
	}
}

func (a *App) saveMode() string {
	if a.git != nil {
		return "git"
	}
	return "local"
}

func (a *App) graph(w http.ResponseWriter, r *http.Request) {
	snapshot := a.snapshot(w)
	if snapshot == nil {
		return
	}
	result, err := graph.Build(r.Context(), a.vault, snapshot)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Printf("build graph: %v", err)
		fail(w, http.StatusInternalServerError, "无法建立笔记关系索引")
		return
	}
	respond(w, result)
}

func (a *App) note(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	if !vault.ValidPath(name) || vault.Kind(name) != "note" {
		fail(w, http.StatusNotFound, "笔记不存在")
		return
	}
	s := a.snapshot(w)
	if s == nil {
		return
	}
	if s.Files[name] == nil {
		fail(w, http.StatusNotFound, "笔记不存在")
		return
	}
	raw, info, err := a.vault.ReadNote(name)
	if err != nil {
		if errors.Is(err, vault.ErrNoteTooLarge) {
			fail(w, http.StatusRequestEntityTooLarge, "笔记超过 8 MiB")
		} else {
			log.Printf("read note: %v", err)
			fail(w, http.StatusNotFound, "无法读取该笔记")
		}
		return
	}
	result, err := markdown.Render(raw, name, s)
	if err != nil {
		log.Printf("render note: %v", err)
		fail(w, http.StatusInternalServerError, "笔记渲染失败")
		return
	}
	respond(w, struct {
		*markdown.Result
		Path     string    `json:"path"`
		Title    string    `json:"title"`
		Source   string    `json:"source"`
		Modified time.Time `json:"modified"`
		Revision string    `json:"revision"`
		GitHead  string    `json:"gitHead"`
	}{result, name, strings.TrimSuffix(path.Base(name), path.Ext(name)), string(raw), info.ModTime(), vault.Revision(raw), a.gitHead(r)})
}

func (a *App) gitHead(r *http.Request) string {
	if a.git != nil {
		return a.git.Head(r.Context())
	}
	return ""
}

type noteInput struct {
	Path     string `json:"path"`
	Source   string `json:"source"`
	Revision string `json:"revision"`
	GitHead  string `json:"gitHead,omitempty"`
}

func decodeNote(w http.ResponseWriter, r *http.Request) (*noteInput, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "请求必须使用 application/json")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 6*vault.MaxNoteSize+4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var payload struct {
		Path     string  `json:"path"`
		Source   *string `json:"source"`
		Revision string  `json:"revision"`
		GitHead  string  `json:"gitHead"`
	}
	err = decoder.Decode(&payload)
	if err == nil {
		var extra any
		if trailing := decoder.Decode(&extra); trailing != io.EOF {
			err = trailing
			if err == nil {
				err = errors.New("trailing JSON")
			}
		}
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			fail(w, http.StatusRequestEntityTooLarge, "请求超过大小限制")
		} else {
			fail(w, http.StatusBadRequest, "无效的 JSON 请求")
		}
		return nil, false
	}
	if payload.Source == nil {
		fail(w, http.StatusBadRequest, "必须明确提供字符串类型的 Markdown 正文")
		return nil, false
	}
	input := noteInput{Path: payload.Path, Source: *payload.Source, Revision: payload.Revision, GitHead: payload.GitHead}
	if !vault.ValidPath(input.Path) || vault.Kind(input.Path) != "note" {
		fail(w, http.StatusBadRequest, "只能使用目录内非隐藏的 Markdown 文件路径")
		return nil, false
	}
	if len(input.Source) > vault.MaxNoteSize {
		fail(w, http.StatusRequestEntityTooLarge, "笔记超过 8 MiB")
		return nil, false
	}
	return &input, true
}

func (a *App) saveNote(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeNote(w, r)
	if !ok {
		return
	}
	write := func() (*vault.SavedNote, error) {
		return a.vault.SaveNote(input.Path, []byte(input.Source), input.Revision, r.Method == http.MethodPost)
	}
	var saved any
	var err error
	if a.git != nil {
		saved, err = a.git.Save(r.Context(), input.GitHead, input.Path, write)
	} else {
		saved, err = write()
	}
	if err != nil {
		switch {
		case errors.Is(err, vault.ErrConflict):
			fail(w, http.StatusConflict, "笔记已变更或同名文件已存在，请重新读取")
		case errors.Is(err, vault.ErrInvalidNote):
			fail(w, http.StatusBadRequest, "路径、版本或内容无效")
		case errors.Is(err, vault.ErrNoteTooLarge):
			fail(w, http.StatusRequestEntityTooLarge, "笔记超过 8 MiB")
		case errors.Is(err, fs.ErrNotExist):
			fail(w, http.StatusNotFound, "笔记或目标目录不存在，请先刷新目录")
		case errors.Is(err, fs.ErrPermission):
			fail(w, http.StatusForbidden, "该笔记或目录没有写入权限")
		default:
			if a.git != nil {
				fail(w, 409, err.Error())
				return
			}
			log.Printf("save note: %v", err)
			fail(w, http.StatusInternalServerError, "保存失败")
		}
		return
	}
	var head string
	note, _ := saved.(*vault.SavedNote)
	if result, ok := saved.(*gitsync.Result); ok && result.Synced {
		head, note = result.GitHead, result.SavedNote
	}
	if note != nil {
		if changes, err := a.updatePublications(r.Context(), head, note); err != nil {
			log.Printf("refresh publications after save: %v", err)
			warning := "笔记已保存，公开副本更新失败，请重试更新公开副本"
			if result, ok := saved.(*gitsync.Result); ok {
				result.Warning = warning
			} else {
				saved = struct {
					*vault.SavedNote
					Warning string `json:"warning"`
				}{saved.(*vault.SavedNote), warning}
			}
		} else {
			a.emitArticleChanges(changes)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
	}
	respond(w, saved)
}

func (a *App) preview(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeNote(w, r)
	if !ok {
		return
	}
	snapshot := a.snapshot(w)
	if snapshot == nil {
		return
	}
	if snapshot.Files[input.Path] == nil {
		snapshot.Files[input.Path] = &vault.Entry{Name: path.Base(input.Path), Path: input.Path, Kind: "note"}
	}
	result, err := markdown.Render([]byte(input.Source), input.Path, snapshot)
	if err != nil {
		fail(w, http.StatusInternalServerError, "预览失败")
		return
	}
	respond(w, result)
}

func (a *App) asset(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	if !vault.ValidPath(name) || vault.Kind(name) != "asset" {
		http.NotFound(w, r)
		return
	}
	f, err := a.vault.OpenFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename*=UTF-8''%s", encodeFilename(path.Base(name))))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func encodeFilename(s string) string {
	var out strings.Builder
	for _, b := range []byte(s) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '.' || b == '-' || b == '_' {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}
