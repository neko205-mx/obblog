package web

import (
	"errors"
	"mime"
	"net/http"
	"path"

	"obblog/internal/vault"
)

func (a *App) listSiteMedia(w http.ResponseWriter, r *http.Request) {
	items, err := a.publications.SiteImages()
	if err != nil {
		fail(w, 500, "无法读取站点图片")
		return
	}
	respond(w, map[string]any{"items": items})
}

func (a *App) uploadSiteMedia(w http.ResponseWriter, r *http.Request) {
	_, data, ok := readImageUpload(w, r)
	if !ok {
		return
	}
	item, err := a.publications.SaveSiteImage(data)
	if errors.Is(err, vault.ErrInvalidImage) {
		fail(w, 415, "站点图片仅支持 PNG、JPEG、GIF、WebP 或 AVIF")
		return
	}
	if err != nil {
		fail(w, 500, "站点图片保存失败")
		return
	}
	w.Header().Set("Location", item.URL)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	respond(w, item)
}

func (a *App) publicSiteMedia(w http.ResponseWriter, r *http.Request) {
	if a.publications == nil {
		http.NotFound(w, r)
		return
	}
	blob := r.PathValue("blob")
	f, err := a.publications.OpenSiteImage(blob)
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
	w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(blob)))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, blob, info.ModTime(), f)
}
