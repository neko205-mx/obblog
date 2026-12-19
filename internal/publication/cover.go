package publication

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"path"
	"strings"
	"unicode"

	"obblog/internal/markdown"
	"obblog/internal/vault"
)

var ErrCover = errors.New("封面不可用：请使用本站公开图片、HTTPS 地址或显式授权的知识库位图")

// PublicCoverURL never returns the private attachment name. Only the site
// media namespace is independent of the publishing article's visibility.
func (a *Article) PublicCoverURL() string {
	if a.CoverBlob != "" {
		return "/media/" + a.ID + "/" + a.CoverBlob
	}
	return a.CoverURL
}

func validCoverURL(value string) bool {
	if value == "" || ValidSiteMediaURL(value) {
		return true
	}
	if len(value) > 2048 || strings.Contains(value, `\`) || strings.ContainsFunc(value, unicode.IsSpace) || strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func (s *Store) prepareCover(v *vault.Vault, snapshot *vault.Snapshot, article *Article, meta markdown.PublicationFrontMatter) error {
	article.CoverBlob, article.CoverURL = "", meta.CoverURL
	if !validCoverURL(meta.CoverURL) || ValidSiteMediaURL(meta.CoverURL) && !s.HasSiteMedia(meta.CoverURL) {
		return ErrCover
	}
	name := meta.CoverAttachment
	if name == "" || article.ExternalImport {
		return nil
	}
	if snapshot == nil || !vault.ValidPath(name) || snapshot.Files[name] == nil || snapshot.Files[name].Kind != "asset" {
		return ErrCover
	}
	file, err := v.OpenFile(name)
	if err != nil {
		return ErrCover
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, vault.MaxImageSize+1))
	if err != nil || len(data) > vault.MaxImageSize {
		return ErrCover
	}
	ext := vault.BitmapExtension(data)
	suffix := strings.ToLower(path.Ext(name))
	if ext == "" || suffix != ext && !(ext == ".jpg" && suffix == ".jpeg") {
		return ErrCover
	}
	// Hash and copy the very bytes we inspected, never reopen a changed file.
	article.CoverBlob, err = s.writeBlob(bytes.NewReader(data), ext)
	return err
}

func validArticleFields(a *Article) bool {
	if len(a.Summary) > 1024 || (a.Format != "" && !markdown.ValidPostFormat(a.Format)) || !markdown.ValidContentFields(a.Fields) || !validCoverURL(a.CoverURL) {
		return false
	}
	if a.CoverBlob == "" {
		return true
	}
	return !a.ExternalImport && a.CoverURL == "" && ValidSiteMediaURL("/site-media/"+a.CoverBlob)
}
