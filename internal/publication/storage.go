package publication

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"obblog/internal/markdown"
	"obblog/internal/vault"
)

const (
	schemaVersion    = 2
	publicationsFile = "publications.json"
	prefsFile        = "preferences.json"
)

// ErrInvalidStore distinguishes unsupported or damaged state from an unavailable vault.
var ErrInvalidStore = errors.New("发布数据格式无效")

type diskState struct {
	Version  int                 `json:"version"`
	GitHead  string              `json:"gitHead,omitempty"`
	Articles map[string]*Article `json:"articles"`
	Blog     *Blog               `json:"blog"`
}

func decodeStrict(r io.Reader, dst any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("JSON 后存在多余内容")
	}
	return nil
}

// A zero word count and an explicit false date policy are both valid. Missing
// fields are not: a reader must never guess them from the Markdown source.
func (a *Article) UnmarshalJSON(raw []byte) error {
	type record Article
	v := struct {
		*record
		Words              *int    `json:"words"`
		UseFrontMatterDate *bool   `json:"useFrontMatterDate"`
		Enabled            *bool   `json:"enabled"`
		Revised            *bool   `json:"revised"`
		ExternalImport     *bool   `json:"externalImport"`
		Source             *string `json:"source"`
	}{record: (*record)(a)}
	if err := decodeStrict(bytes.NewReader(raw), &v); err != nil {
		return err
	}
	if v.Words == nil || *v.Words < 0 || v.UseFrontMatterDate == nil || v.Enabled == nil || v.Revised == nil || v.ExternalImport == nil || v.Source == nil {
		return errors.New("文章缺少必需字段或字数无效")
	}
	a.Words, a.UseFrontMatterDate = *v.Words, *v.UseFrontMatterDate
	a.Enabled, a.Revised, a.ExternalImport, a.Source = *v.Enabled, *v.Revised, *v.ExternalImport, *v.Source
	return nil
}

// Only a missing file represents a new store. Never rewrite state on open.
func (s *Store) readState(name string, dst any, version *int) (bool, error) {
	path := filepath.Join(s.dir, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || (name != publicationsFile && info.Size() > 1<<20) {
		return false, fmt.Errorf("%w：%s 文件类型或大小无效", ErrInvalidStore, name)
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = decodeStrict(f, dst)
	if *version != schemaVersion && (*version != 0 || err == nil) {
		return false, fmt.Errorf("%w：%s 不支持版本 %d，仅接受版本 %d", ErrInvalidStore, name, *version, schemaVersion)
	}
	if err != nil {
		return false, fmt.Errorf("%w：%s：%v", ErrInvalidStore, name, err)
	}
	return true, nil
}

func (s *Store) load() error {
	var prefs struct {
		Version int              `json:"version"`
		Values  map[string]*bool `json:"values"`
	}
	if found, err := s.readState(prefsFile, &prefs, &prefs.Version); err != nil {
		return err
	} else if found {
		if prefs.Values == nil {
			return fmt.Errorf("%w：%s 缺少偏好设置", ErrInvalidStore, prefsFile)
		}
		for key, value := range prefs.Values {
			if !knownPreference(key) || value == nil {
				return fmt.Errorf("%w：%s 设置项 %q 无效", ErrInvalidStore, prefsFile, key)
			}
			s.values[key] = *value
		}
	}
	var state diskState
	found, err := s.readState(publicationsFile, &state, &state.Version)
	if err != nil || !found {
		return err
	}
	if err := state.validate(); err != nil {
		return fmt.Errorf("%w：%s：%v", ErrInvalidStore, publicationsFile, err)
	}
	s.articles, s.blog, s.gitHead = state.Articles, state.Blog, state.GitHead
	return nil
}

func (state *diskState) validate() error {
	if state.Articles == nil || state.Blog == nil {
		return errors.New("缺少文章集合或博客配置")
	}
	if state.GitHead != "" {
		if _, err := hex.DecodeString(state.GitHead); err != nil || (len(state.GitHead) != 40 && len(state.GitHead) != 64) {
			return errors.New("无效的发布同步版本")
		}
	}
	if err := state.Blog.validate(); err != nil {
		return err
	}
	ids := map[string]bool{}
	type origin struct {
		site string
		cid  int64
	}
	imports := map[origin]bool{}
	for name, a := range state.Articles {
		if a == nil || !validArticleFields(a) || a.Path != name || !vault.ValidPath(name) || vault.Kind(name) != "note" || !validID(a.ID) || ids[a.ID] || a.Title == "" || a.PublishedAt.IsZero() || a.UpdatedAt.IsZero() || len(a.Source) > vault.MaxNoteSize || a.Assets == nil || a.References == nil {
			return errors.New("无效的文章发布记录")
		}
		ids[a.ID] = true
		if a.ExternalImport {
			key := origin{a.TypechoSite, a.TypechoID}
			if !ValidTypechoSite(key.site) || key.cid <= 0 || imports[key] || a.UseFrontMatterDate || len(a.Assets) != 0 || len(a.References) != 0 {
				return errors.New("无效或重复的 Typecho 导入记录")
			}
			imports[key] = true
		} else if a.TypechoSite != "" || a.TypechoID != 0 {
			return errors.New("普通文章不应携带 Typecho 身份")
		}
		for asset, blob := range a.Assets {
			if !vault.ValidPath(asset) || vault.Kind(asset) != "asset" || !validBlob(blob) {
				return errors.New("无效的发布附件记录")
			}
		}
		for _, entry := range a.References {
			if entry == nil || !vault.ValidPath(entry.Path) || vault.Kind(entry.Path) != entry.Kind {
				return errors.New("无效的发布链接记录")
			}
		}
	}
	return nil
}

func (b *Blog) validate() error {
	metadata, err := normalizeBlogMetadata(b.BlogMetadata)
	if err != nil || metadata != b.BlogMetadata || !templateThemeID.MatchString(b.PublicTheme) {
		return ErrInvalidBlogMetadata
	}
	if err := b.validateMenus(); err != nil {
		return err
	}
	if b.Pages == nil || len(b.Pages) > PageLimit {
		return ErrInvalidPage
	}
	seen := map[string]bool{}
	for _, p := range b.Pages {
		if p == nil || seen[p.Slug] || p.CreatedAt.IsZero() || p.UpdatedAt.Before(p.CreatedAt) {
			return ErrInvalidPage
		}
		input := PageInput{Slug: p.Slug, Title: p.Title, Source: p.Source, Template: p.Template}
		for theme, fields := range p.ThemeFields {
			if !templateThemeID.MatchString(theme) || fields == nil || !markdown.ValidContentFields(fields) {
				return ErrInvalidPage
			}
		}
		if clean, err := validatePage(input); err != nil || clean.Title != input.Title || clean.Slug != input.Slug {
			return ErrInvalidPage
		}
		seen[p.Slug] = true
	}
	return nil
}

// Writers hold the store lock and swap their in-memory state only on success.
func (s *Store) writeState(name string, state any) error {
	target := filepath.Join(s.dir, name)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(name)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(state); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), target)
}
