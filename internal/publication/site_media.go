package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"obblog/internal/vault"
)

const siteMediaPrefix = "/site-media/"

var siteMediaBlob = regexp.MustCompile(`^[0-9a-f]{64}\.(png|jpg|webp|gif|avif)$`)

func ValidSiteMediaURL(value string) bool {
	return strings.HasPrefix(value, siteMediaPrefix) && siteMediaBlob.MatchString(strings.TrimPrefix(value, siteMediaPrefix))
}

type SiteImage struct {
	URL  string `json:"url"`
	Size int64  `json:"size"`
}

// File names are content addresses, never a user-supplied path. The directory
// only contains images explicitly uploaded as site assets (not post blobs).
func (s *Store) mediaRoot() (*os.Root, error) {
	name := filepath.Join(s.dir, "site-media")
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	return os.OpenRoot(name)
}

func (s *Store) SiteImages() ([]SiteImage, error) {
	items := []SiteImage{}
	root, err := s.mediaRoot()
	if errors.Is(err, fs.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !siteMediaBlob.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			items = append(items, SiteImage{URL: siteMediaPrefix + entry.Name(), Size: info.Size()})
		}
	}
	return items, nil
}

func (s *Store) OpenSiteImage(blob string) (*os.File, error) {
	if !siteMediaBlob.MatchString(blob) {
		return nil, fs.ErrNotExist
	}
	root, err := s.mediaRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(blob)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	return root.Open(blob)
}

func (s *Store) HasSiteMedia(value string) bool {
	if !ValidSiteMediaURL(value) {
		return false
	}
	f, err := s.OpenSiteImage(strings.TrimPrefix(value, siteMediaPrefix))
	if err != nil {
		return false
	}
	f.Close()
	return true
}

func (s *Store) SaveSiteImage(data []byte) (SiteImage, error) {
	if len(data) > vault.MaxImageSize {
		return SiteImage{}, vault.ErrImageTooLarge
	}
	ext := vault.BitmapExtension(data)
	if ext == "" {
		return SiteImage{}, vault.ErrInvalidImage
	}
	hash := sha256.Sum256(data)
	blob := hex.EncodeToString(hash[:]) + ext
	result := SiteImage{URL: siteMediaPrefix + blob, Size: int64(len(data))}
	dir := filepath.Join(s.dir, "site-media")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return SiteImage{}, err
	}
	root, err := s.mediaRoot()
	if err != nil {
		return SiteImage{}, err
	}
	defer root.Close()
	if s.HasSiteMedia(result.URL) {
		return result, nil
	}
	name := ".upload-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return SiteImage{}, err
	}
	defer root.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return SiteImage{}, err
	}
	if err = root.Link(name, blob); err != nil && !(errors.Is(err, fs.ErrExist) && s.HasSiteMedia(result.URL)) {
		return SiteImage{}, err
	}
	return result, nil
}
