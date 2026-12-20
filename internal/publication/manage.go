package publication

import (
	"io/fs"
	"time"

	"obblog/internal/vault"
)

// SetPublishedBatch updates existing records in a single store transaction.
func (s *Store) SetPublishedBatch(v *vault.Vault, paths []string, enabled bool) (int, error) {
	changed, _, err := s.SetPublishedBatchWithChanges(v, paths, enabled)
	return changed, err
}

// SetPublishedBatchWithChanges returns one event payload per toggled copy.
func (s *Store) SetPublishedBatchWithChanges(v *vault.Vault, paths []string, enabled bool) (int, []ArticleChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range paths {
		if s.articles[path] == nil {
			return 0, nil, fs.ErrNotExist
		}
	}
	next := cloneMap(s.articles)
	var snapshot *vault.Snapshot
	changed := 0
	var changes []ArticleChange
	for _, path := range paths {
		previous := next[path]
		if previous.Enabled == enabled {
			continue
		}
		article := *previous
		if enabled {
			var err error
			if snapshot == nil {
				snapshot, err = v.Scan()
				if err != nil {
					return 0, nil, err
				}
			}
			if snapshot.Files[path] == nil {
				return 0, nil, fs.ErrNotExist
			}
			copy, err := s.copy(v, snapshot, previous, "")
			if err != nil {
				return 0, nil, err
			}
			article = *copy
		}
		article.Enabled = enabled
		next[path] = &article
		changed++
		kind := ChangeUnpublished
		if enabled {
			kind = ChangePublished
		}
		changes = append(changes, articleChange(&article, kind))
	}
	if changed == 0 {
		return 0, nil, nil
	}
	if err := s.persist(next, s.blog, s.gitHead); err != nil {
		return 0, nil, err
	}
	return changed, changes, nil
}

// SetPublishedDate changes the date without altering availability or content.
func (s *Store) SetPublishedDate(path string, date time.Time) (*Article, error) {
	article, _, err := s.SetPublishedDateWithChanges(path, date)
	return article, err
}

func (s *Store) SetPublishedDateWithChanges(path string, date time.Time) (*Article, []ArticleChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.articles[path]
	if previous == nil {
		return nil, nil, fs.ErrNotExist
	}
	article := *previous
	article.PublishedAt = date.UTC()
	article.UseFrontMatterDate = false
	next := cloneMap(s.articles)
	next[path] = &article
	changes := changesBetween(map[string]*Article{path: previous}, map[string]*Article{path: &article})
	if err := s.persist(next, s.blog, s.gitHead); err != nil {
		return nil, nil, err
	}
	return &article, changes, nil
}
