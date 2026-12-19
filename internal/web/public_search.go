package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"golang.org/x/net/html"

	"obblog/internal/publication"
)

const (
	maxSearchDocuments = 20_000
	maxSearchBytes     = 32 << 20
)

var errSearchLimit = errors.New("公开搜索索引超过容量限制")

// The cache holds only an immutable projection of one site's public snapshot.
// Files in the selected theme can change without a publication write.
type searchIndexKey struct {
	generation uint64
	theme      string
	formats    [publication.PageLimit]string
}

type publicSearchIndex struct {
	mu       sync.Mutex
	building chan struct{}
	key      searchIndexKey
	docs     []searchDocument
	err      error
}

type searchItem struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Excerpt string `json:"excerpt"`
}

type searchDocument struct {
	item searchItem
	text string
}

type searchResult struct {
	Items      []searchItem `json:"items"`
	Total      int          `json:"total"`
	Page       int          `json:"page"`
	Limit      int          `json:"limit"`
	TotalPages int          `json:"totalPages"`
}

func (a *App) publicSearch(w http.ResponseWriter, r *http.Request) {
	f, err := parsePostQuery(r.URL.RawQuery, "q", "page", "limit")
	if err != nil || f.Query == "" {
		fail(w, http.StatusBadRequest, "请提供非空关键词和有效的分页参数")
		return
	}
	ctx := r.Context()
	docs, err := a.searchDocuments(ctx)
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, errSearchLimit) {
		fail(w, http.StatusServiceUnavailable, errSearchLimit.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法生成公开搜索索引")
		return
	}
	result := searchResult{Items: make([]searchItem, 0, f.Limit), Page: f.Page, Limit: f.Limit}
	needle := strings.ToLower(strings.Join(strings.Fields(f.Query), " "))
	start := (f.Page - 1) * f.Limit
	for _, doc := range docs {
		if ctx.Err() != nil {
			return
		}
		if !strings.Contains(doc.text, needle) {
			continue
		}
		if result.Total >= start && len(result.Items) < f.Limit {
			result.Items = append(result.Items, doc.item)
		}
		result.Total++
	}
	result.TotalPages = (result.Total + f.Limit - 1) / f.Limit
	respond(w, result)
}

func (a *App) searchKey() searchIndexKey {
	if a.publications == nil {
		return searchIndexKey{}
	}
	generation, id, templates := a.publications.SearchState()
	key := searchIndexKey{generation: generation, theme: id}
	if templates != [publication.PageLimit]string{} {
		theme := a.publicThemeFor(id)
		key.theme = theme.info.ID
		for i, template := range templates {
			if item, ok := theme.pageTemplate(template); ok {
				key.formats[i] = item.Format
			}
		}
	}
	return key
}

func (a *App) searchDocuments(ctx context.Context) ([]searchDocument, error) {
	idx := &a.searchIndex
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := a.searchKey()
		idx.mu.Lock()
		if idx.key == key && (idx.docs != nil || idx.err != nil) {
			docs, err := idx.docs, idx.err
			idx.mu.Unlock()
			return docs, err
		}
		// A single builder per site. Waiters can abandon the request and
		// take a fresh snapshot on wake, even if the builder was cancelled.
		if done := idx.building; done != nil {
			idx.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
				continue
			}
		}
		idx.building = make(chan struct{})
		idx.mu.Unlock()

		// Don't combine a new snapshot with an older page format list, or
		// serve an index invalidated by a withdrawal while it was building.
		q := a.publicQuery()
		var docs []searchDocument
		var err error
		current := q.generation == key.generation
		if current {
			docs, err = buildSearchDocuments(ctx, q, key)
			current = a.searchKey() == key
		}
		idx.mu.Lock()
		if current && (err == nil || errors.Is(err, errSearchLimit)) {
			idx.key, idx.docs, idx.err = key, docs, err
		}
		close(idx.building)
		idx.building = nil
		idx.mu.Unlock()
		if !current {
			continue
		}
		return docs, err
	}
}

func buildSearchDocuments(ctx context.Context, q *PublicQuery, key searchIndexKey) ([]searchDocument, error) {
	count := len(q.posts) + len(q.blog.Pages)
	if count > maxSearchDocuments {
		return nil, errSearchLimit
	}
	docs := make([]searchDocument, 0, count)
	remaining := maxSearchBytes
	add := func(kind, title, link, markup, summary string, tags, categories []string) error {
		body, err := visibleSearchText(markup)
		if err != nil {
			return err
		}
		// Separate fields so a phrase cannot accidentally span two labels.
		text := strings.ToLower(strings.Join([]string{title, strings.Join(tags, "\n"), strings.Join(categories, "\n"), summary, body}, "\n"))
		excerpt := summary
		if excerpt == "" {
			excerpt = body
		}
		n := 0
		for i := range excerpt {
			if n == 140 {
				excerpt = excerpt[:i] + "…"
				break
			}
			n++
		}
		remaining -= len(text) + len(title) + len(link) + len(excerpt)
		if remaining < 0 {
			return errSearchLimit
		}
		docs = append(docs, searchDocument{searchItem{kind, strings.Clone(title), link, strings.Clone(excerpt)}, text})
		return ctx.Err()
	}
	for _, post := range q.posts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rendered, err := publication.Render(post, q.articles)
		if err != nil {
			return nil, err
		}
		if err := add("post", post.Title, publication.URL(post.ID), rendered.HTML, post.Summary, post.Tags, post.Categories); err != nil {
			return nil, err
		}
	}
	for i, page := range q.blog.Pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rendered, err := renderStandalone(page.Source, q.articles, key.formats[i])
		if err != nil {
			return nil, err
		}
		if err := add("page", page.Title, publication.PageURL(page.Slug), rendered.HTML, "", nil, nil); err != nil {
			return nil, err
		}
	}
	return docs, nil
}

// Auto-links can display their destination as text. Keep descriptive link
// labels, but don't put a URL or its query string in the index or excerpt.
var searchURL = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.\-]*://|www\.|mailto:)[^\s<>]+`)

func visibleSearchText(markup string) (string, error) {
	root, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
		case html.ElementNode:
			switch n.Data {
			case "head", "script", "style", "template", "noscript", "title", "annotation", "annotation-xml":
				return
			}
			for _, attr := range n.Attr {
				if attr.Key == "hidden" || attr.Key == "aria-hidden" && strings.EqualFold(attr.Val, "true") {
					return
				}
			}
			// Preserve text across inline formatting, separate block elements.
			switch n.Data {
			case "p", "div", "br", "hr", "li", "td", "th", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "blockquote":
				b.WriteByte(' ')
				defer b.WriteByte(' ')
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return strings.Join(strings.Fields(searchURL.ReplaceAllString(b.String(), " ")), " "), nil
}
