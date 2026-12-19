// Package publication persists explicit public copies separately from the vault.
package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"obblog/internal/markdown"
	"obblog/internal/vault"
)

type Article struct {
	Summary     string                  `json:"summary,omitempty"`
	Sticky      bool                    `json:"sticky,omitempty"`
	Format      string                  `json:"format,omitempty"`
	CoverURL    string                  `json:"coverURL,omitempty"`
	CoverBlob   string                  `json:"coverBlob,omitempty"`
	Fields      map[string]any          `json:"fields,omitempty"`
	ID          string                  `json:"id"`
	Path        string                  `json:"path"`
	Title       string                  `json:"title"`
	Tags        []string                `json:"tags,omitempty"`
	Categories  []string                `json:"categories,omitempty"`
	Words       int                     `json:"words"`
	Enabled     bool                    `json:"enabled"`
	PublishedAt time.Time               `json:"publishedAt"`
	UpdatedAt   time.Time               `json:"updatedAt"`
	Revised     bool                    `json:"revised"`
	Source      string                  `json:"source"`
	References  map[string]*vault.Entry `json:"references"`
	Assets      map[string]string       `json:"assets"`
	// Follow YAML dates until the administrator explicitly sets a publication date.
	UseFrontMatterDate bool `json:"useFrontMatterDate"`
	// Never resolve references from imported documents against the live vault.
	ExternalImport bool `json:"externalImport"`
	// File paths can change. The source site and cid do not follow YAML edits.
	TypechoSite string `json:"typechoSite,omitempty"`
	TypechoID   int64  `json:"typechoId,omitempty"`
}

// BlogMetadata is the editable presentation of the site. Page edits are a
// separate operation and never pass through the site settings request.
type BlogMetadata struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Author      string `json:"author"`
	// Accent is a lowercase #rrggbb color chosen from a fixed palette.
	Accent string `json:"accent"`
	// Theme is "light", "dark" or "auto" (follow the reader's preference).
	Theme  string `json:"theme"`
	Footer string `json:"footer"`
}

// Blog includes standalone pages for persistence and public navigation.
// Embedding BlogMetadata preserves the flat blog object in publications.json.
type Blog struct {
	BlogMetadata
	Pages        []*BlogPage                  `json:"pages"`
	PublicTheme  string                       `json:"publicTheme"`
	Menus        []Menu                       `json:"menus,omitempty"`
	MenuBindings map[string]map[string]string `json:"menuBindings,omitempty"`
	MenuNonce    string                       `json:"menuNonce,omitempty"`
}

type Store struct {
	mu         sync.RWMutex
	dir        string
	articles   map[string]*Article
	blog       *Blog
	values     map[string]bool
	gitHead    string
	generation uint64 // In-memory public snapshot revision, scoped to this store.
}

func Open(data, source string) (*Store, error) {
	abs, err := filepath.Abs(data)
	if err != nil {
		return nil, err
	}
	// Resolving the nearest existing ancestor also handles a not-yet-created data directory.
	canonical := func(name string) string {
		parent, err := filepath.EvalSymlinks(name)
		if err == nil {
			return parent
		}
		if filepath.Dir(name) == name {
			return name
		}
		parts := []string{filepath.Base(name)}
		for name = filepath.Dir(name); ; name = filepath.Dir(name) {
			if parent, err = filepath.EvalSymlinks(name); err == nil {
				for i := len(parts) - 1; i >= 0; i-- {
					parent = filepath.Join(parent, parts[i])
				}
				return parent
			}
			if filepath.Dir(name) == name {
				return name
			}
			parts = append(parts, filepath.Base(name))
		}
	}
	abs = canonical(abs)
	source, err = filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	source = canonical(source)
	rel, err := filepath.Rel(source, abs)
	if err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
		return nil, errors.New("发布数据目录不能位于笔记库内，请调整 -data")
	}
	hash := sha256.Sum256([]byte(source))
	s := &Store{dir: filepath.Join(abs, "publications", hex.EncodeToString(hash[:16])), articles: map[string]*Article{}, blog: DefaultBlog(), values: map[string]bool{}}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && id == strings.ToLower(id)
}

func validBlob(name string) bool {
	base := strings.TrimSuffix(name, path.Ext(name))
	if len(base) != 64 || vault.Kind(name) != "asset" || path.Base(name) != name {
		return false
	}
	_, err := hex.DecodeString(base)
	return err == nil
}

// Returned articles and maps are immutable; writers replace the entire state.
func (s *Store) Snapshot() map[string]*Article {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneMap(s.articles)
}

// SearchState reads just the publication revision and page template IDs. Their
// order matches PublicSnapshot when both reads have the same generation.
func (s *Store) SearchState() (generation uint64, theme string, templates [PageLimit]string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i, page := range s.blog.Pages {
		templates[i] = page.Template
	}
	return s.generation, s.blog.PublicTheme, templates
}

// PublicSnapshot keeps navigation, search and post visibility at the same
// publication revision. Articles are immutable after publication.
func (s *Store) PublicSnapshot() (map[string]*Article, *Blog, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	visible := make(map[string]*Article)
	for name, article := range s.articles {
		if article.Enabled {
			visible[name] = article
		}
	}
	return visible, cloneBlog(s.blog), s.generation
}

func cloneMap(source map[string]*Article) map[string]*Article {
	result := make(map[string]*Article, len(source))
	for name, article := range source {
		result[name] = article
	}
	return result
}

func Published(articles map[string]*Article) []*Article {
	list := []*Article{}
	for _, article := range articles {
		if article.Enabled {
			list = append(list, article)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].PublishedAt.Equal(list[j].PublishedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].PublishedAt.After(list[j].PublishedAt)
	})
	return list
}

func URL(id string) string { return "/posts/" + id }

func Render(article *Article, articles map[string]*Article) (*markdown.Result, error) {
	rendered, err := markdown.RenderWithOptions([]byte(article.Source), article.Path, nil, markdown.RenderOptions{
		Resolve: func(from, target string, wiki bool) (*vault.Entry, error) {
			if target == "" {
				return &vault.Entry{Path: article.Path, Kind: "note"}, nil
			}
			if entry := article.References[referenceKey(target, wiki)]; entry != nil {
				return entry, nil
			}
			return nil, fs.ErrNotExist
		},
		NoteURL: func(name, fragment string) string {
			target := articles[name]
			if target == nil || !target.Enabled {
				return ""
			}
			href := URL(target.ID)
			if fragment != "" {
				href += "#" + url.PathEscape(markdown.Slug(fragment))
			}
			return href
		},
		AssetURL: func(name string) string {
			if blob := article.Assets[name]; blob != "" {
				return "/media/" + article.ID + "/" + blob
			}
			return "/media/missing"
		},
	})
	if err != nil {
		return nil, err
	}
	rendered.Properties = "" // Raw properties never leave the public renderer.
	return rendered, nil
}

func referenceKey(target string, wiki bool) string {
	if wiki {
		return "wiki:" + target
	}
	return "markdown:" + target
}

// Set toggles one copy or changes its date. Repeating an enabled toggle does not
// silently refresh the body; Refresh is tied to explicit sync/save operations.
func (s *Store) Set(v *vault.Vault, name string, enabled bool, date *time.Time, head, revision string) (*Article, error) {
	article, _, err := s.SetWithChanges(v, name, enabled, date, head, revision)
	return article, err
}

// SetWithChanges is Set plus the committed public transitions. Callers use the
// changes to publish events after the store write, never before it.
func (s *Store) SetWithChanges(v *vault.Vault, name string, enabled bool, date *time.Time, head, revision string) (*Article, []ArticleChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneMap(s.articles)
	previous := next[name]
	if !vault.ValidPath(name) || vault.Kind(name) != "note" {
		return nil, nil, fs.ErrNotExist
	}
	if previous == nil && !enabled {
		return nil, nil, fs.ErrNotExist
	}
	if date != nil && (date.IsZero() || date.Year() < 1 || date.Year() > 9999 || date.After(time.Now().Add(time.Minute))) {
		return nil, nil, errors.New("发布时间不能晚于当前时间")
	}
	var article Article
	if previous != nil {
		article = *previous
	} else {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return nil, nil, err
		}
		now := time.Now().UTC()
		article = Article{ID: hex.EncodeToString(id), Path: name, PublishedAt: now, UpdatedAt: now, UseFrontMatterDate: true}
	}
	if date != nil {
		article.PublishedAt = date.UTC()
		article.UseFrontMatterDate = false
	}
	if enabled && (previous == nil || !previous.Enabled) {
		if revision == "" {
			return nil, nil, vault.ErrConflict
		}
		snapshot, err := v.Scan()
		if err != nil {
			return nil, nil, err
		}
		copy, err := s.copy(v, snapshot, &article, revision)
		if err != nil {
			return nil, nil, err
		}
		article = *copy
	}
	article.Enabled = enabled
	next[name] = &article
	if s.gitHead != "" {
		head = s.gitHead
	}
	before := map[string]*Article{}
	if previous != nil {
		before[name] = previous
	}
	changes := changesBetween(before, map[string]*Article{name: &article})
	if err := s.persist(next, s.blog, head); err != nil {
		return nil, nil, err
	}
	return &article, changes, nil
}

func (s *Store) copy(v *vault.Vault, snapshot *vault.Snapshot, previous *Article, expected string) (*Article, error) {
	raw, _, err := v.ReadNote(previous.Path)
	if err != nil {
		return nil, err
	}
	// The editor may race an external writer. Publish exactly the checked
	// bytes, rather than reopening the path after checking its revision.
	if expected != "" && vault.Revision(raw) != expected {
		return nil, vault.ErrConflict
	}
	return s.copySource(v, snapshot, previous, raw)
}

func (s *Store) copySource(v *vault.Vault, snapshot *vault.Snapshot, previous *Article, raw []byte) (*Article, error) {
	article := *previous
	article.Source = string(raw)
	meta, err := markdown.ExtractPublicationFrontMatter(raw)
	if err != nil {
		return nil, err
	}
	article.Summary, article.Sticky, article.Format, article.Fields = meta.Summary, meta.Sticky, meta.Format, meta.Fields
	if err := s.prepareCover(v, snapshot, &article, meta); err != nil {
		return nil, err
	}
	article.Title, article.Tags, article.Categories = meta.Title, meta.Tags, meta.Categories
	if article.UseFrontMatterDate && !meta.Date.IsZero() && !meta.Date.After(time.Now()) {
		article.PublishedAt = meta.Date
	}
	article.References = map[string]*vault.Entry{}
	article.Assets = map[string]string{}
	var refs []markdown.Reference
	if !article.ExternalImport {
		refs = markdown.ExtractBody(raw).Links
	}
	for _, ref := range refs {
		var entry *vault.Entry
		var err error
		if ref.Wiki {
			entry, err = snapshot.ResolveWiki(article.Path, ref.Target)
		} else {
			entry, err = snapshot.Resolve(article.Path, ref.Target)
		}
		if err != nil {
			continue
		}
		article.References[referenceKey(ref.Target, ref.Wiki)] = entry
		if entry.Kind != "asset" {
			continue
		}
		if _, exists := article.Assets[entry.Path]; exists {
			continue
		}
		blob, err := s.copyAsset(v, entry.Path)
		if err != nil {
			return nil, fmt.Errorf("copy attachment %s: %w", entry.Path, err)
		}
		article.Assets[entry.Path] = blob
	}
	article.Enabled = true
	rendered, err := Render(&article, map[string]*Article{article.Path: &article})
	if err != nil {
		return nil, err
	}
	article.Words = rendered.Words
	if article.Title == "" {
		if len(rendered.Headings) > 0 && rendered.Headings[0].Level == 1 {
			article.Title = strings.TrimSpace(rendered.Headings[0].Text)
		}
		if article.Title == "" {
			article.Title = strings.TrimSuffix(path.Base(article.Path), path.Ext(article.Path))
		}
	}
	oldAssets, _ := json.Marshal(previous.Assets)
	newAssets, _ := json.Marshal(article.Assets)
	old := *previous
	old.Enabled = true
	oldRendered, err := Render(&old, map[string]*Article{old.Path: &old})
	if err != nil {
		return nil, err
	}
	if previous.References != nil && (oldRendered.HTML != rendered.HTML || previous.Title != article.Title || string(oldAssets) != string(newAssets) ||
		previous.Summary != article.Summary || previous.Sticky != article.Sticky || previous.Format != article.Format ||
		previous.PublicCoverURL() != article.PublicCoverURL() || !maps.Equal(previous.Fields, article.Fields) ||
		!slices.Equal(previous.Tags, article.Tags) || !slices.Equal(previous.Categories, article.Categories)) {
		article.UpdatedAt = time.Now().UTC()
		article.Revised = true
	}
	return &article, nil
}

func (s *Store) copyAsset(v *vault.Vault, name string) (string, error) {
	source, err := v.OpenFile(name)
	if err != nil {
		return "", err
	}
	defer source.Close()
	return s.writeBlob(source, strings.ToLower(path.Ext(name)))
}

func (s *Store) writeBlob(source io.Reader, ext string) (string, error) {
	dir := filepath.Join(s.dir, "blobs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".copy-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(io.MultiWriter(f, hash), source); err != nil {
		return "", err
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	blob := hex.EncodeToString(hash.Sum(nil)) + ext
	if err = os.Rename(f.Name(), filepath.Join(dir, blob)); err != nil {
		return "", err
	}
	return blob, nil
}

// Refresh publishes only enabled notes. Removed sources are withdrawn; the
// original ID and publication date policy are retained for re-publication.
func (s *Store) Refresh(v *vault.Vault, renames map[string]string, head string, saved *vault.SavedNote) error {
	_, err := s.RefreshWithChanges(v, renames, head, saved)
	return err
}

// RefreshWithChanges reports only public transitions. Renames and private
// YAML/comment edits keep the same revision and produce no event.
func (s *Store) RefreshWithChanges(v *vault.Vault, renames map[string]string, head string, saved *vault.SavedNote) ([]ArticleChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.articles) == 0 {
		return nil, nil
	}
	snapshot, err := v.Scan()
	if err != nil {
		return nil, err
	}
	next := cloneMap(s.articles)
	for old, name := range renames {
		if article := next[old]; article != nil && next[name] == nil && vault.ValidPath(name) && vault.Kind(name) == "note" {
			moved := *article
			moved.Path = name
			delete(next, old)
			next[name] = &moved
		}
	}
	for name, previous := range next {
		if !previous.Enabled {
			continue
		}
		var expected string
		if saved != nil && saved.Path == name {
			if snapshot.Files[name] == nil || saved.Revision == "" {
				return nil, vault.ErrConflict
			}
			expected = saved.Revision
		}
		if snapshot.Files[name] == nil {
			removed := *previous
			removed.Enabled = false
			next[name] = &removed
			continue
		}
		article, err := s.copy(v, snapshot, previous, expected)
		if err != nil {
			return nil, err
		}
		next[name] = article
	}
	changes := changesBetween(s.articles, next)
	if err := s.persist(next, s.blog, head); err != nil {
		return nil, err
	}
	return changes, nil
}

func (s *Store) Head() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gitHead
}

func (s *Store) persist(next map[string]*Article, blog *Blog, head string) error {
	state := diskState{Version: schemaVersion, Articles: next, Blog: blog, GitHead: head}
	if err := s.writeState(publicationsFile, state); err != nil {
		return err
	}
	s.articles = next
	s.blog = blog
	s.gitHead = head
	s.generation++
	return nil
}

func (s *Store) OpenAsset(id, blob string) (*os.File, string, error) {
	if !validID(id) || !validBlob(blob) {
		return nil, "", fs.ErrNotExist
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, article := range s.articles {
		if article.ID != id || !article.Enabled {
			continue
		}
		if blob == article.CoverBlob {
			f, err := os.Open(filepath.Join(s.dir, "blobs", blob))
			return f, "cover" + path.Ext(blob), err
		}
		for name, stored := range article.Assets {
			if stored == blob {
				f, err := os.Open(filepath.Join(s.dir, "blobs", blob))
				return f, path.Base(name), err
			}
		}
	}
	return nil, "", fs.ErrNotExist
}

// DefaultBlog is what a fresh installation serves before anything is configured.
func DefaultBlog() *Blog {
	return &Blog{BlogMetadata: BlogMetadata{Title: "OB Journal", Description: "文章与笔记", Accent: "#406c50", Theme: "auto", Footer: "OB Journal"}, Pages: []*BlogPage{}, PublicTheme: "default"}
}

// Accents is the fixed palette offered by the settings page. Arbitrary values
// are rejected so a saved color can never break contrast or inject CSS.
var Accents = []string{"#406c50", "#2f6f8f", "#8a5a3b", "#7a4b6d", "#3f5d7d", "#a0403f", "#5c6b2f", "#3a3a3a"}

var themes = map[string]bool{"light": true, "dark": true, "auto": true}

const (
	maxBlogTitle = 120
	maxBlogText  = 400
)

func trimLimit(value string, limit int) string {
	value = strings.TrimSpace(value)
	if len(value) > limit {
		// Limits are in bytes, but a persisted string must end on a rune boundary.
		for limit > 0 && !utf8.RuneStart(value[limit]) {
			limit--
		}
		value = strings.TrimSpace(value[:limit])
	}
	return value
}

func normalizeBlogMetadata(b BlogMetadata) (BlogMetadata, error) {
	b.Title = trimLimit(b.Title, maxBlogTitle)
	if b.Title == "" {
		return BlogMetadata{}, errors.New("博客标题不能为空")
	}
	b.Description = trimLimit(b.Description, maxBlogText)
	b.Author = trimLimit(b.Author, maxBlogTitle)
	b.Footer = trimLimit(b.Footer, maxBlogText)
	b.Accent = strings.ToLower(strings.TrimSpace(b.Accent))
	if !slices.Contains(Accents, b.Accent) {
		return BlogMetadata{}, errors.New("无效的博客主题色")
	}
	b.Theme = strings.ToLower(strings.TrimSpace(b.Theme))
	if !themes[b.Theme] {
		return BlogMetadata{}, errors.New("无效的博客配色模式")
	}
	return b, nil
}

func cloneBlog(b *Blog) *Blog {
	out := *b
	out.Menus = cloneMenus(b.Menus)
	out.MenuBindings = cloneMenuBindings(b.MenuBindings)
	out.Pages = make([]*BlogPage, 0, len(b.Pages))
	for _, page := range b.Pages {
		copied := *page
		copied.ThemeFields = cloneThemeFields(page.ThemeFields)
		out.Pages = append(out.Pages, &copied)
	}
	return &out
}

// Blog returns the current site configuration for the public templates.
func (s *Store) Blog() *Blog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneBlog(s.blog)
}

// Metadata returns site settings without collecting page content.
func (s *Store) Metadata() BlogMetadata {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.blog.BlogMetadata
}

// ErrInvalidBlogMetadata identifies invalid site settings independently of
// filesystem errors.
var ErrInvalidBlogMetadata = errors.New("无效的博客配置")

// SetBlog replaces site metadata while preserving the current pages under the
// same lock as page writes and article publication.
func (s *Store) SetBlog(b BlogMetadata) (BlogMetadata, error) {
	cleaned, err := normalizeBlogMetadata(b)
	if err != nil {
		return BlogMetadata{}, fmt.Errorf("%w: %v", ErrInvalidBlogMetadata, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.blog
	next.BlogMetadata = cleaned
	if err := s.persist(s.articles, &next, s.gitHead); err != nil {
		return BlogMetadata{}, err
	}
	return cleaned, nil
}

func (s *Store) PublicTheme() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.blog.PublicTheme
}

// SetPublicTheme only changes the selected template package.
func (s *Store) SetPublicTheme(id string) error {
	if !templateThemeID.MatchString(id) {
		return errors.New("无效的博客主题标识")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.blog
	next.PublicTheme = id
	return s.persist(s.articles, &next, s.gitHead)
}
