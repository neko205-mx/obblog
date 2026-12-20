package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"math/rand/v2"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"obblog/internal/markdown"
	"obblog/internal/publication"
	"obblog/internal/vault"
)

const (
	defaultPostLimit         = 20
	maxPostLimit             = 100
	maxPageNumber            = 1_000_000
	maxTemplateQueries       = 32
	maxQueryRows             = 500
	maxQueryScans            = 200_000
	maxWidgetTemplateQueries = 8
	maxWidgetQueryRows       = 100
	maxWidgetQueryScans      = 50_000
)

// A comparable, normalized key for both HTTP and template queries. ID lists
// use comma-separated public IDs. Neither input accepts a vault path.
type postQuery struct {
	Format   string `json:"format,omitempty"`
	HasCover string `json:"hasCover,omitempty"`
	Query    string `json:"q"`
	Tag      string `json:"tag"`
	Category string `json:"category"`
	Year     int    `json:"year,omitempty"`
	Month    int    `json:"month,omitempty"`
	Include  string `json:"include,omitempty"`
	Exclude  string `json:"exclude,omitempty"`
	OrderBy  string `json:"orderBy"`
	Order    string `json:"order"`
	Page     int    `json:"-"`
	Limit    int    `json:"-"`
	related  string
	random   bool
	recent   bool
}

var publicPostID = regexp.MustCompile(`^[a-f0-9]{32}$`)

// Endpoints that support a subset of the list filters pass an allowlist.
func parsePostQuery(raw string, allowed ...string) (postQuery, error) {
	if len(raw) > 16<<10 {
		return postQuery{}, errors.New("查询参数过长")
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return postQuery{}, errors.New("无效的查询参数")
	}
	return postQueryFromValues(values, allowed...)
}

func postQueryFromValues(values url.Values, allowed ...string) (postQuery, error) {
	f := postQuery{Page: 1, Limit: defaultPostLimit, OrderBy: "published", Order: "desc"}
	for key, entries := range values {
		if len(allowed) != 0 && !slices.Contains(allowed, key) {
			return f, fmt.Errorf("不支持的查询参数 %q", key)
		}
		if len(entries) != 1 || !utf8.ValidString(entries[0]) {
			return f, errors.New("无效或重复的查询参数")
		}
		v := strings.TrimSpace(entries[0])
		bad := fmt.Errorf("无效的查询参数 %q", key)
		switch key {
		case "q", "tag", "category":
			if len(v) > 512 || key != "q" && len(v) > 256 {
				return f, bad
			}
			switch key {
			case "q":
				f.Query = v
			case "tag":
				f.Tag = v
			case "category":
				f.Category = v
			}
		case "include", "exclude":
			ids := strings.Split(v, ",")
			if len(ids) > maxPostLimit {
				return f, bad
			}
			for _, id := range ids {
				if !publicPostID.MatchString(id) {
					return f, bad
				}
			}
			slices.Sort(ids)
			v = strings.Join(slices.Compact(ids), ",")
			if key == "include" {
				f.Include = v
			} else {
				f.Exclude = v
			}
		case "format":
			if !markdown.ValidPostFormat(v) {
				return f, bad
			}
			f.Format = v
		case "hasCover":
			if v != "true" && v != "false" {
				return f, bad
			}
			f.HasCover = v
		case "orderBy":
			if v != "published" && v != "updated" && v != "title" {
				return f, bad
			}
			f.OrderBy = v
		case "order":
			if v != "asc" && v != "desc" {
				return f, bad
			}
			f.Order = v
		case "page", "limit", "year", "month":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > maxPageNumber || key == "limit" && n > maxPostLimit || key == "year" && n > 9999 || key == "month" && n > 12 {
				return f, bad
			}
			switch key {
			case "page":
				f.Page = n
			case "limit":
				f.Limit = n
			case "year":
				f.Year = n
			case "month":
				f.Month = n
			}
		default:
			return f, bad
		}
	}
	return f, nil
}

func (f postQuery) params() url.Values {
	v := url.Values{}
	for k, x := range map[string]string{"format": f.Format, "hasCover": f.HasCover, "q": f.Query, "tag": f.Tag, "category": f.Category, "include": f.Include, "exclude": f.Exclude} {
		if x != "" {
			v.Set(k, x)
		}
	}
	if f.Year > 0 {
		v.Set("year", strconv.Itoa(f.Year))
	}
	if f.Month > 0 {
		v.Set("month", strconv.Itoa(f.Month))
	}
	if f.Limit > 0 && f.Limit != defaultPostLimit {
		v.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.OrderBy != "" && f.OrderBy != "published" {
		v.Set("orderBy", f.OrderBy)
	}
	if f.Order != "" && f.Order != "desc" {
		v.Set("order", f.Order)
	}
	return v
}

func (f postQuery) link(path string, page int) string {
	v := f.params()
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

type pagination struct {
	Page       int    `json:"page"`
	Limit      int    `json:"limit"`
	Total      int    `json:"total"`
	TotalPages int    `json:"totalPages"`
	PrevURL    string `json:"prevURL"`
	NextURL    string `json:"nextURL"`
}

func (f postQuery) pagination(path string, total int) pagination {
	p := pagination{Page: f.Page, Limit: f.Limit, Total: total, TotalPages: (total + f.Limit - 1) / f.Limit}
	if p.Page > 1 && p.Page <= p.TotalPages {
		p.PrevURL = f.link(path, p.Page-1)
	}
	if p.Page < p.TotalPages {
		p.NextURL = f.link(path, p.Page+1)
	}
	return p
}

var errQueryRows = fmt.Errorf("模板累计查询结果超过 %d 条", maxQueryRows)

type postResult struct {
	Items []themePost `json:"posts"`
	pagination
}

// PublicQuery is scoped to one render, including partials. Never put this
// object (which holds source records) into a template's data or a JSON result.
type PublicQuery struct {
	postFields contentFields
	articles   map[string]*publication.Article
	blog       *publication.Blog
	generation uint64
	posts      []*publication.Article
	byID       map[string]int
	cache      map[postQuery]postResult
	excerpts   map[string]string
	notes      map[string]*vault.Entry
	taxonomy   *archiveTaxonomy
	ctx        context.Context
	queryUsage
	widgetUsage queryUsage
}

func (a *App) publicQuery() *PublicQuery {
	if a.publications == nil {
		return newPublicQuery(nil, publication.DefaultBlog(), 0)
	}
	return newPublicQuery(a.publications.PublicSnapshot())
}

// publicQueryWithContext bounds plugin work in this render by the HTTP request.
func (a *App) publicQueryWithContext(ctx context.Context) *PublicQuery {
	q := a.publicQuery()
	q.ctx = ctx
	return q
}

func newPublicQuery(articles map[string]*publication.Article, blog *publication.Blog, generation uint64) *PublicQuery {
	q := &PublicQuery{
		articles: articles, blog: blog, generation: generation,
		posts: publication.Published(articles), byID: make(map[string]int, len(articles)),
		cache: make(map[postQuery]postResult), excerpts: make(map[string]string),
		ctx: context.Background(),
	}
	for i, p := range q.posts {
		q.byID[p.ID] = i
	}
	return q
}

func (q *PublicQuery) adjacent(id string) (previous, next *themePost) {
	i, ok := q.byID[id]
	if !ok {
		return nil, nil
	}
	at := func(i int) *themePost {
		if i < 0 || i >= len(q.posts) {
			return nil
		}
		p := q.postFields.summary(q.posts[i], nil)
		return &p
	}
	return at(i + 1), at(i - 1)
}

func termSet(list []string) map[string]bool {
	set := make(map[string]bool, len(list))
	for _, item := range list {
		set[termKey(item)] = true
	}
	return set
}

func (q *PublicQuery) matching(f postQuery) []*publication.Article {
	var tags, categories map[string]bool
	if f.related != "" {
		i, ok := q.byID[f.related]
		if !ok {
			return nil
		}
		tags = termSet(q.posts[i].Tags)
		categories = termSet(q.posts[i].Categories)
	}
	include, exclude := termSet(strings.Split(f.Include, ",")), termSet(strings.Split(f.Exclude, ","))
	needle, tag, category := termKey(f.Query), termKey(f.Tag), termKey(f.Category)
	contains := func(s string) bool { return strings.Contains(termKey(s), needle) }
	has := func(list []string, key string) bool {
		return key == "" || slices.ContainsFunc(list, func(s string) bool { return termKey(s) == key })
	}
	matches := make([]*publication.Article, 0, len(q.posts))
	for _, p := range q.posts {
		if f.Format != "" && f.Format != p.Format && !(f.Format == "standard" && p.Format == "") {
			continue
		}
		if f.HasCover != "" && (f.HasCover == "true") != (p.PublicCoverURL() != "") {
			continue
		}
		if f.Include != "" && !include[p.ID] || exclude[p.ID] || f.related == p.ID {
			continue
		}
		if f.related != "" && !slices.ContainsFunc(p.Tags, func(s string) bool { return tags[termKey(s)] }) && !slices.ContainsFunc(p.Categories, func(s string) bool { return categories[termKey(s)] }) {
			continue
		}
		if f.Year != 0 || f.Month != 0 {
			y, m, _ := p.PublishedAt.In(blogTimeZone).Date()
			if f.Year != 0 && f.Year != y || f.Month != 0 && f.Month != int(m) {
				continue
			}
		}
		if !has(p.Tags, tag) || !has(p.Categories, category) {
			continue
		}
		if needle != "" && !contains(p.Title) && !slices.ContainsFunc(p.Tags, contains) && !slices.ContainsFunc(p.Categories, contains) {
			continue
		}
		matches = append(matches, p)
	}
	if f.random {
		rand.Shuffle(len(matches), func(i, j int) { matches[i], matches[j] = matches[j], matches[i] })
	} else if f.OrderBy != "published" || f.Order != "desc" {
		slices.SortFunc(matches, func(a, b *publication.Article) int {
			var c int
			switch f.OrderBy {
			case "title":
				c = strings.Compare(a.Title, b.Title)
			case "updated":
				c = a.UpdatedAt.Compare(b.UpdatedAt)
			default:
				c = a.PublishedAt.Compare(b.PublishedAt)
			}
			if c == 0 {
				return strings.Compare(a.ID, b.ID)
			}
			if f.Order == "desc" {
				return -c
			}
			return c
		})
	}
	// Pinned posts lead the default feed, but never change chronological
	// neighbors, random picks, or the order of related posts.
	if !f.random && !f.recent && f.related == "" && f.OrderBy == "published" && f.Order == "desc" {
		slices.SortStableFunc(matches, func(a, b *publication.Article) int {
			if a.Sticky == b.Sticky {
				return 0
			}
			if a.Sticky {
				return -1
			}
			return 1
		})
	}
	return matches
}

// Always paginate before rendering. Reuse only public summaries, never full
// documents, so an additional query doesn't retain every page's HTML.
func (q *PublicQuery) list(f postQuery, remaining int) (postResult, error) {
	matches := q.matching(f)
	start := min(len(matches), (f.Page-1)*f.Limit)
	page := matches[start:min(len(matches), start+f.Limit)]
	if len(page) > remaining {
		return postResult{}, errQueryRows
	}
	result := postResult{Items: make([]themePost, 0, len(page)), pagination: f.pagination("/", len(matches))}
	for _, p := range page {
		excerpt, ok := q.excerpts[p.ID]
		if !ok && p.Summary == "" {
			rendered, err := publication.Render(p, q.articles)
			if err != nil {
				return postResult{}, errors.New("无法渲染公开摘要")
			}
			excerpt = rendered.Excerpt
			q.excerpts[p.ID] = excerpt
		}
		item := q.postFields.summary(p, nil)
		if item.Excerpt == "" {
			item.Excerpt = excerpt
		}
		result.Items = append(result.Items, item)
	}
	q.cache[f] = result
	return result, nil
}

type queryUsage struct{ calls, rows, scans int }

func (q *PublicQuery) templateList(f postQuery) (postResult, error) {
	return q.budgetedList(f, &q.queryUsage, queryUsage{maxTemplateQueries, maxQueryRows, maxQueryScans})
}

// Slots share cached results, but a cache miss never spends the layout's allowance.
func (q *PublicQuery) widgetList(f postQuery) (postResult, error) {
	return q.budgetedList(f, &q.widgetUsage, queryUsage{maxWidgetTemplateQueries, maxWidgetQueryRows, maxWidgetQueryScans})
}

func (q *PublicQuery) budgetedList(f postQuery, used *queryUsage, limit queryUsage) (postResult, error) {
	if f.Limit < 1 || f.Limit > maxPostLimit {
		return postResult{}, errors.New("查询数量必须在 1–100 之间")
	}
	if result, ok := q.cache[f]; ok {
		return result, nil
	}
	if used.calls >= limit.calls {
		return postResult{}, fmt.Errorf("模板查询超过 %d 次", limit.calls)
	}
	if used.scans+len(q.posts) > limit.scans {
		return postResult{}, fmt.Errorf("模板累计扫描超过 %d 篇文章", limit.scans)
	}
	used.calls++
	used.scans += len(q.posts)
	result, err := q.list(f, limit.rows-used.rows)
	used.rows += len(result.Items)
	return result, err
}

func queryDict(args ...any) (map[string]any, error) {
	if len(args)%2 != 0 {
		return nil, errors.New("dict 需要成对的查询键和值")
	}
	m := map[string]any{}
	for i := 0; i < len(args); i += 2 {
		key, ok := args[i].(string)
		if !ok || key == "" {
			return nil, errors.New("无效的查询键")
		}
		if _, exists := m[key]; exists {
			return nil, errors.New("重复查询键")
		}
		m[key] = args[i+1]
	}
	return m, nil
}

func queryFunctions(q *PublicQuery) template.FuncMap {
	short := func(n any, random bool, related string) ([]themePost, error) {
		// A numeric theme setting is a JSON float64; literals and counts are ints.
		limit, ok := n.(int)
		if value, isNumber := n.(float64); isNumber && value >= 1 && value <= maxPostLimit && value == float64(int(value)) {
			limit, ok = int(value), true
		}
		if !ok {
			return nil, errors.New("查询数量必须是 1–100 之间的整数")
		}
		f := postQuery{Page: 1, Limit: limit, OrderBy: "published", Order: "desc", random: random, related: related, recent: !random && related == ""}
		r, err := q.templateList(f)
		return r.Items, err
	}
	return template.FuncMap{
		"dict": queryDict,
		"queryPosts": func(args map[string]any) (postResult, error) {
			values := url.Values{}
			for k, v := range args {
				switch v.(type) {
				case bool:
					if k != "hasCover" {
						return postResult{}, errors.New("只有 hasCover 接受布尔值")
					}
					values.Set(k, fmt.Sprint(v))
				case string, int, float64:
					values.Set(k, fmt.Sprint(v))
				default:
					return postResult{}, errors.New("查询参数只接受字符串、布尔值和数字")
				}
			}
			f, err := postQueryFromValues(values)
			if err != nil {
				return postResult{}, err
			}
			return q.templateList(f)
		},
		"recentPosts": func(n any) ([]themePost, error) { return short(n, false, "") },
		"randomPosts": func(n any) ([]themePost, error) { return short(n, true, "") },
		"relatedPosts": func(id string, n any) ([]themePost, error) {
			if !publicPostID.MatchString(id) {
				return nil, errors.New("无效的相关文章 ID")
			}
			return short(n, false, id)
		},
	}
}
