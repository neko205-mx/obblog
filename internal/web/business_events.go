package web

import (
	"obblog/internal/events"
	"obblog/internal/publication"
)

// Rendering never calls these helpers. They run only after a store commit
// succeeds, using the committed article/page revision for deduplication.
func (a *App) emitEvent(kind, resourceID, revision string) {
	if a.events == nil || resourceID == "" || revision == "" {
		return
	}
	a.events.Publish(events.New(kind, resourceID, revision))
}

func (a *App) emitArticleChanges(changes []publication.ArticleChange) {
	for _, change := range changes {
		var kind string
		switch change.Kind {
		case publication.ChangePublished:
			kind = events.PostPublished
		case publication.ChangeUpdated:
			kind = events.PostUpdated
		case publication.ChangeUnpublished:
			kind = events.PostUnpublished
		}
		a.emitEvent(kind, change.ID, change.Revision)
	}
}

func themeRevision(t publicTheme) string {
	if revision := t.settingsRevision(); revision != "" {
		return revision
	}
	return t.info.Version
}
