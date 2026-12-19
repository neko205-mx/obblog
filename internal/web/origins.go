package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"obblog/internal/config"
)

// Only the reader-only mux sets this capability. A Host header or a theme ID
// alone is never sufficient to enable code on the management application.
type readerOriginKey struct{}

func readerRequest(r *http.Request) bool {
	v, _ := r.Context().Value(readerOriginKey{}).(bool)
	return v
}

type siteOrigins struct {
	public, admin string
	proxy         netip.Addr
}

func (o siteOrigins) secureAdmin() bool { return strings.HasPrefix(o.admin, "https://") }
func (o siteOrigins) cookiePath(normal string) string {
	if o.secureAdmin() {
		return "/"
	}
	return normal
}

func originHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || raw == "" || config.RecoveryOrigin(u.Scheme, u.Host) != raw {
		return ""
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4In6() || (u.Scheme != "https" && !ip.IsLoopback()) {
			return ""
		}
		return host
	}
	if u.Scheme != "https" && host != "localhost" {
		return ""
	}
	// Reject ambiguous numeric host spellings and non-canonical DNS labels.
	if len(host) > 253 || strings.Trim(host, ".0123456789") == "" {
		return ""
	}
	for _, part := range strings.Split(host, ".") {
		if part == "" || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return ""
		}
	}
	return host
}

// ConfigureOrigins is a startup option, never writable through a web form.
func (rt *Runtime) ConfigureOrigins(public, admin, proxy string) error {
	if public == "" && admin == "" && proxy == "" {
		return nil
	}
	p, a := originHost(public), originHost(admin)
	if p == "" || a == "" || p == a || strings.HasPrefix(public, "http:") != strings.HasPrefix(admin, "http:") {
		return errors.New("-public-origin 和 -admin-origin 必须同时指定不同主机的规范 HTTPS 源（仅本机允许 HTTP，无路径或末尾斜杠）")
	}
	o := siteOrigins{public: public, admin: admin}
	if proxy != "" {
		ip, err := netip.ParseAddr(proxy)
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
			return errors.New("-trusted-origin-proxy 必须是明确的代理 IP")
		}
		o.proxy = ip.Unmap()
	}
	rt.origins = o
	if rt.app != nil {
		rt.app.setOrigins(o)
	}
	return nil
}

func (a *App) setOrigins(o siteOrigins) {
	a.origins = o
	if o.public == "" {
		return
	}
	mux := http.NewServeMux()
	a.themeRoutes(mux)
	a.publicRoutes(mux)
	mux.HandleFunc("GET /theme-client.mjs", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		a.static(w, r, "theme-client.mjs")
	})
	mux.HandleFunc("GET /theme-modules/{id}/{digest}/{file...}", a.serveModule)
	mux.HandleFunc("GET /theme-preview/{id}", a.interactivePreview)
	a.reader = mux
}

func (o siteOrigins) requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if h := r.Header.Values("X-Forwarded-Proto"); len(h) > 0 {
		peer := peerAddress(r)
		if len(h) != 1 || !(peer.IsLoopback() || (o.proxy.IsValid() && peer == o.proxy)) {
			return ""
		}
		scheme = h[0]
	}
	return config.RecoveryOrigin(scheme, r.Host)
}

func (rt *Runtime) routeOrigin(w http.ResponseWriter, r *http.Request) {
	o := rt.origins
	if o.public == "" {
		rt.serve(w, r)
		return
	}
	path := r.URL.Path
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	// The local container probe carries a private IP Host, not the external origin.
	if path == "/healthz" && read && peerAddress(r).IsLoopback() {
		rt.serve(w, r)
		return
	}
	switch o.requestOrigin(r) {
	case o.public:
		if !read || r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker" {
			http.NotFound(w, r)
			return
		}
		rt.mu.RLock()
		defer rt.mu.RUnlock()
		if rt.closed || rt.app == nil || rt.app.reader == nil {
			http.NotFound(w, r)
			return
		}
		r = r.Clone(context.WithValue(r.Context(), readerOriginKey{}, true))
		r.Header.Del("Cookie")
		r.Header.Del("Authorization")
		rt.app.reader.ServeHTTP(w, r)
	case o.admin:
		// Keep the preview's inert styles and media usable from an opaque sandbox.
		if strings.HasPrefix(path, "/admin/") || strings.HasPrefix(path, "/install") {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		}
		if !read {
			origins := r.Header.Values("Origin")
			if len(origins) != 1 || origins[0] != o.admin {
				fail(w, 403, "管理写入必须来自已配置的管理源")
				return
			}
		}
		// The management side needs inert styles/images for previews. Reading an
		// article from the editor, however, must open the public site, not a second
		// copy of the theme under the administrator's host.
		switch first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/"); first {
		case "admin", "install", "theme.css", "archive.css", "blog.css", "page-templates.css", "media", "site-media", "theme-assets", "theme-media", "healthz":
			rt.serve(w, r)
		case "", "posts", "pages", "archives", "author", "404":
			if !read {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, o.public+r.URL.RequestURI(), http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	default:
		fail(w, http.StatusMisdirectedRequest, "请求来源未配置")
	}
}
