package publication

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// ChangeKind describes a committed public-copy transition. It is deliberately
// narrower than a store operation: a no-op refresh or a private YAML edit is
// not an update.
type ChangeKind string

const (
	ChangePublished   ChangeKind = "published"
	ChangeUpdated     ChangeKind = "updated"
	ChangeUnpublished ChangeKind = "unpublished"
)

// ArticleChange is emitted only after persist succeeds. It carries the public
// ID and a revision of the published state, never a vault path or source copy.
type ArticleChange struct {
	Kind     ChangeKind
	ID       string
	Revision string
}

// Revision hashes the public state of an article. A rename, a private YAML
// property edit, or a change to an unpublished source does not alter it.
// UpdatedAt is part of the state because the publisher only advances it when
// the rendered body or a public field actually changes.
func (a *Article) Revision() string {
	if a == nil {
		return ""
	}
	state := struct {
		Assets      map[string]string
		Fields      map[string]any
		ID          string
		Title       string
		Summary     string
		Format      string
		CoverBlob   string
		CoverURL    string
		Tags        []string
		Categories  []string
		Words       int
		Enabled     bool
		Sticky      bool
		Revised     bool
		PublishedAt time.Time
		UpdatedAt   time.Time
	}{
		Assets: a.Assets, Fields: a.Fields, ID: a.ID, Title: a.Title, Summary: a.Summary, Format: a.Format,
		CoverBlob: a.CoverBlob, CoverURL: a.PublicCoverURL(), Tags: a.Tags, Categories: a.Categories,
		Words: a.Words, Enabled: a.Enabled, Sticky: a.Sticky, Revised: a.Revised,
		PublishedAt: a.PublishedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(),
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func articleChange(article *Article, kind ChangeKind) ArticleChange {
	return ArticleChange{Kind: kind, ID: article.ID, Revision: article.Revision()}
}

// changesBetween compares article states by public ID, so a rename is not an
// update and a withdrawn source is an unpublish.
func changesBetween(before, after map[string]*Article) []ArticleChange {
	old := make(map[string]*Article, len(before))
	for _, article := range before {
		if article != nil {
			old[article.ID] = article
		}
	}
	var changes []ArticleChange
	for _, article := range after {
		if article == nil {
			continue
		}
		previous := old[article.ID]
		if previous == nil {
			if article.Enabled {
				changes = append(changes, articleChange(article, ChangePublished))
			}
			continue
		}
		switch {
		case article.Enabled && !previous.Enabled:
			changes = append(changes, articleChange(article, ChangePublished))
		case !article.Enabled && previous.Enabled:
			changes = append(changes, articleChange(article, ChangeUnpublished))
		case article.Enabled && previous.Enabled && article.Revision() != previous.Revision():
			changes = append(changes, articleChange(article, ChangeUpdated))
		}
	}
	slices.SortFunc(changes, func(a, b ArticleChange) int {
		if a.ID != b.ID {
			return strings.Compare(a.ID, b.ID)
		}
		return strings.Compare(string(a.Kind), string(b.Kind))
	})
	return changes
}
