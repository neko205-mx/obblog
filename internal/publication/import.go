package publication

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"time"

	"obblog/internal/vault"
)

// An empty site selects the default namespace. Named sites can share
// the same cid without sharing a filename or published article.
var typechoSite = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

func ValidTypechoSite(site string) bool { return site == "" || typechoSite.MatchString(site) }

func TypechoPath(site string, id int64) string {
	if site != "" {
		site += "-"
	}
	return fmt.Sprintf("typecho/%s%d.md", site, id)
}

// Index enabled and withdrawn posts by their persisted site and cid.
func TypechoArticles(articles map[string]*Article, site string) (map[int64]*Article, error) {
	byID := make(map[int64]*Article)
	for _, a := range articles {
		if !a.ExternalImport || a.TypechoSite != site {
			continue
		}
		if a.TypechoID <= 0 || byID[a.TypechoID] != nil {
			return nil, errors.New("此来源的 Typecho 记录缺少有效 ID 或 ID 重复")
		}
		byID[a.TypechoID] = a
	}
	return byID, nil
}

// ImportNote identifies a just-written note without trusting its live revision.
type ImportNote struct {
	ID             int64
	Path, Revision string
	PublishedAt    time.Time
}

// ImportExternalNotes publishes the whole batch in one atomic store transaction.
// Existing publication records (including withdrawn articles) are never edited.
func (s *Store) ImportExternalNotes(v *vault.Vault, site string, notes []ImportNote, head string) ([]*Article, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(notes) == 0 {
		return nil, nil
	}
	if !ValidTypechoSite(site) {
		return nil, vault.ErrConflict
	}
	byID, err := TypechoArticles(s.articles, site)
	if err != nil {
		return nil, vault.ErrConflict
	}
	next := cloneMap(s.articles)
	created := make([]*Article, 0, len(notes))
	now := time.Now()
	for _, note := range notes {
		if note.ID <= 0 || byID[note.ID] != nil || note.Path != TypechoPath(site, note.ID) || next[note.Path] != nil {
			return nil, vault.ErrConflict
		}
		if !vault.ValidRevision(note.Revision) || note.PublishedAt.IsZero() || note.PublishedAt.Year() < 1 || note.PublishedAt.After(now) {
			return nil, vault.ErrConflict
		}
		raw, _, err := v.ReadNote(note.Path)
		if err != nil {
			return nil, err
		}
		if vault.Revision(raw) != note.Revision {
			return nil, vault.ErrConflict
		}
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return nil, err
		}
		article, err := s.copySource(v, nil, &Article{
			ID: hex.EncodeToString(id), Path: note.Path, PublishedAt: note.PublishedAt.UTC(), UpdatedAt: note.PublishedAt.UTC(),
			ExternalImport: true, TypechoSite: site, TypechoID: note.ID,
		}, raw, nil)
		if err != nil {
			return nil, err
		}
		next[note.Path] = article
		created = append(created, article)
	}
	// The caller reconciles pending renames before advancing the watermark.
	// A failed persist leaves both the old records and old watermark intact.
	if head == "" {
		head = s.gitHead
	}
	if err := s.persist(next, s.blog, head); err != nil {
		return nil, err
	}
	return created, nil
}
