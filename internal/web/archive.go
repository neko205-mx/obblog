package web

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"
)

const archivePath = "/archives"

// Keep archive year boundaries and visible post dates in the same time zone.
var blogTimeZone = time.FixedZone("CST", 8*60*60)

type archiveTerm struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Count    int    `json:"count,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

type archiveStats struct {
	Categories int `json:"categories"`
	Posts      int `json:"posts"`
	Tags       int `json:"tags"`
	Words      int `json:"words"`
}

type archiveYear struct {
	Year  string      `json:"year"`
	Open  bool        `json:"open"`
	Posts []themePost `json:"posts"`
}

type archiveData struct {
	Title                string
	Stats                archiveStats
	Tags, Categories     []archiveTerm
	Years                []archiveYear
	Query, Tag, Category string
	Matches              int
	SearchFields         []searchField
	Filtered             bool
}

type searchField struct{ Name, Value string }

func termKey(s string) string { return strings.ToLower(s) }

func articleTerms(values []string, category bool) []archiveTerm {
	list := make([]archiveTerm, 0, len(values))
	for _, name := range values {
		f := postQuery{Tag: name}
		if category {
			f = postQuery{Category: name}
		}
		list = append(list, archiveTerm{Name: name, URL: f.link(archivePath, 1)})
	}
	return list
}

func addTerms(index map[string]archiveTerm, terms []string) {
	seen := map[string]bool{}
	for _, name := range terms {
		key := termKey(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		term := index[key]
		if term.Count == 0 {
			term.Name = name
		}
		term.Count++
		index[key] = term
	}
}

func archiveTerms(index map[string]archiveTerm, f postQuery, category bool) []archiveTerm {
	result := make([]archiveTerm, 0, len(index))
	for key, item := range index {
		next := f
		if category {
			item.Selected = key == termKey(f.Category)
			next.Category = item.Name
			if item.Selected {
				next.Category = ""
			}
		} else {
			item.Selected = key == termKey(f.Tag)
			next.Tag = item.Name
			if item.Selected {
				next.Tag = ""
			}
		}
		item.URL = next.link(archivePath, 1)
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b archiveTerm) int {
		if a.Count != b.Count {
			return cmp.Compare(b.Count, a.Count)
		}
		return strings.Compare(termKey(a.Name), termKey(b.Name))
	})
	return result
}

// Counts always cover the entire publication snapshot. Filtered archives
// have their own toggle links; only unfiltered links can be shared with slots.
type archiveTaxonomy struct {
	stats                   archiveStats
	tags, categories        map[string]archiveTerm
	tagLinks, categoryLinks []archiveTerm
}

func (q *PublicQuery) terms() *archiveTaxonomy {
	if q.taxonomy == nil {
		tax := &archiveTaxonomy{tags: map[string]archiveTerm{}, categories: map[string]archiveTerm{}}
		for _, article := range q.posts {
			tax.stats.Posts++
			tax.stats.Words += article.Words
			addTerms(tax.tags, article.Tags)
			addTerms(tax.categories, article.Categories)
		}
		tax.stats.Tags = len(tax.tags)
		tax.stats.Categories = len(tax.categories)
		q.taxonomy = tax
	}
	return q.taxonomy
}

func (q *PublicQuery) termCloud(category bool) []archiveTerm {
	t := q.terms()
	if category {
		if t.categoryLinks == nil {
			t.categoryLinks = archiveTerms(t.categories, postQuery{}, true)
		}
		return t.categoryLinks
	}
	if t.tagLinks == nil {
		t.tagLinks = archiveTerms(t.tags, postQuery{}, false)
	}
	return t.tagLinks
}

func (q *PublicQuery) archive(f postQuery) archiveData {
	data := archiveData{Title: "归档", Query: f.Query, Tag: f.Tag, Category: f.Category, Filtered: f.Query != "" || f.Tag != "" || f.Category != "" || f.Year != 0 || f.Month != 0 || f.Include != "" || f.Exclude != "" || f.Format != "" || f.HasCover != ""}
	tax := q.terms()
	data.Stats = tax.stats
	params := f.params()
	if len(params) == 0 {
		data.Tags = q.termCloud(false)
		data.Categories = q.termCloud(true)
	} else {
		data.Tags = archiveTerms(tax.tags, f, false)
		data.Categories = archiveTerms(tax.categories, f, true)
	}
	keys := make([]string, 0, len(params))
	for key := range params {
		if key != "q" {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		data.SearchFields = append(data.SearchFields, searchField{key, params.Get(key)})
	}
	return data
}

func (archive *archiveData) group(result postResult) {
	archive.Matches = result.Total
	archive.Years = []archiveYear{}
	for _, post := range result.Items {
		year := post.PublishedAt.In(blogTimeZone).Format("2006")
		if len(archive.Years) == 0 || archive.Years[len(archive.Years)-1].Year != year {
			archive.Years = append(archive.Years, archiveYear{Year: year, Open: len(archive.Years) == 0 || archive.Filtered})
		}
		group := &archive.Years[len(archive.Years)-1]
		group.Posts = append(group.Posts, post)
	}
}

func (a *App) renderPostList(w http.ResponseWriter, r *http.Request, path, raw string, preview *publicTheme) {
	f, err := parsePostQuery(raw)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	q := a.publicQueryWithContext(r.Context())
	theme := a.themeForRequest(q, preview)
	if path == "/author" && q.blog.Author == "" {
		a.writeThemedPage(w, "404", newThemeData(q.blog), theme, preview != nil, q)
		return
	}
	q.postFields = theme.postFields
	result, err := q.list(f, maxPostLimit)
	if err != nil {
		fail(w, 500, "文章渲染失败")
		return
	}
	view := "index"
	data := newThemeData(q.blog)
	data.Posts = result.Items
	data.Pagination = f.pagination(path, result.Total)
	if path != "/" {
		archive := q.archive(f)
		switch {
		case path == "/author":
			view = "author"
			archive.Title = q.blog.Author
		case f.Query != "":
			view = "search"
			archive.Title = "搜索：" + f.Query
		case f.Category != "":
			view = "category"
			archive.Title = "分类：" + f.Category
		case f.Tag != "":
			view = "tag"
			archive.Title = "标签：" + f.Tag
		default:
			view = "archive"
		}
		archive.group(result)
		data.Archive = &archive
	}
	if preview != nil {
		data.Pagination.wrapPreview(preview.info.ID)
	}
	a.writeThemedPage(w, view, data, theme, preview != nil, q)
}
