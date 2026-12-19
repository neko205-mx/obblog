package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MenuLimit      = 16
	MenuItemLimit  = 64
	MenuDepthLimit = 3
)

var (
	menuID          = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	ErrInvalidMenu  = errors.New("菜单无效")
	ErrMenuConflict = errors.New("菜单或主题位置已更改，请重新读取后再保存")
)

// Menus belong to the site. A theme binds its own positions to these IDs.
type Menu struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Items []MenuItem `json:"items"`
}

type MenuItem struct {
	Title    string     `json:"title"`
	Type     string     `json:"type"`
	Target   string     `json:"target"`
	Children []MenuItem `json:"children"`
}

func ValidMenuID(id string) bool { return menuID.MatchString(id) }

func ValidMenuLabel(label string) bool {
	return len(label) <= 120 && strings.TrimSpace(label) != "" && utf8.ValidString(label) && !strings.ContainsFunc(label, unicode.IsControl)
}

func validMenuTarget(item MenuItem) bool {
	s := item.Target
	if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return false
	}
	switch item.Type {
	case "home", "archive":
		return s == ""
	case "post":
		return validID(s)
	case "page":
		return validPageSlug(s)
	case "category", "tag":
		return s != "" && len(s) <= 256 && s == strings.TrimSpace(s)
	case "external":
		if len(s) > 2048 || strings.Contains(s, `\`) || strings.ContainsFunc(s, unicode.IsSpace) {
			return false
		}
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") || strings.Contains(u.Path, `\`) || strings.ContainsFunc(u.Path, unicode.IsControl) {
			return false
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			return err == nil && n > 0 && n <= 65535
		}
		return true
	}
	return false
}

func validateItems(items []MenuItem, depth int, remaining *int) error {
	if len(items) == 0 {
		return nil
	}
	if depth > MenuDepthLimit || len(items) > *remaining {
		return fmt.Errorf("%w：每个菜单最多 %d 项、%d 层", ErrInvalidMenu, MenuItemLimit, MenuDepthLimit)
	}
	*remaining -= len(items)
	for _, item := range items {
		if !ValidMenuLabel(item.Title) || !validMenuTarget(item) {
			return fmt.Errorf("%w：请检查菜单项标题、类型和目标", ErrInvalidMenu)
		}
		if err := validateItems(item.Children, depth+1, remaining); err != nil {
			return err
		}
	}
	return nil
}

func menuIDs(menus []Menu) (map[string]bool, error) {
	if len(menus) > MenuLimit {
		return nil, fmt.Errorf("%w：最多可创建 %d 个菜单", ErrInvalidMenu, MenuLimit)
	}
	ids := make(map[string]bool, len(menus))
	for _, menu := range menus {
		if !ValidMenuID(menu.ID) || ids[menu.ID] || !ValidMenuLabel(menu.Name) || menu.Items == nil {
			return nil, fmt.Errorf("%w：菜单标识重复、名称或内容无效", ErrInvalidMenu)
		}
		remaining := MenuItemLimit
		if err := validateItems(menu.Items, 1, &remaining); err != nil {
			return nil, err
		}
		ids[menu.ID] = true
	}
	return ids, nil
}

// Targets may be withdrawn and themes removed. Persist their references but
// never accept malformed data or a binding with no corresponding site menu.
func (b *Blog) validateMenus() error {
	ids, err := menuIDs(b.Menus)
	if err != nil {
		return err
	}
	if (len(b.Menus) > 0 || len(b.MenuBindings) > 0) && b.MenuNonce == "" {
		return ErrInvalidMenu
	}
	for theme, bindings := range b.MenuBindings {
		if !templateThemeID.MatchString(theme) || bindings == nil || len(bindings) > MenuLimit {
			return ErrInvalidMenu
		}
		for location, id := range bindings {
			if !ValidMenuID(location) || !ids[id] {
				return ErrInvalidMenu
			}
		}
	}
	return nil
}

func cloneMenuItems(items []MenuItem) []MenuItem {
	out := make([]MenuItem, len(items))
	for i, item := range items {
		out[i] = item
		out[i].Children = cloneMenuItems(item.Children)
	}
	return out
}

func cloneMenus(menus []Menu) []Menu {
	out := slices.Clone(menus)
	for i := range out {
		out[i].Items = cloneMenuItems(out[i].Items)
	}
	return out
}

func cloneMenuBindings(bindings map[string]map[string]string) map[string]map[string]string {
	out := maps.Clone(bindings)
	for theme, m := range out {
		out[theme] = maps.Clone(m)
	}
	return out
}

// VisibleMenuTargets is derived solely from the same public snapshot as the
// page being rendered. Use the same case folding as the archive filters.
type VisibleMenuTargets map[string]map[string]bool

func NewMenuTargets(pages []*BlogPage, posts []*Article) VisibleMenuTargets {
	visible := VisibleMenuTargets{"page": {}, "post": {}, "tag": {}, "category": {}}
	for _, page := range pages {
		visible["page"][page.Slug] = true
	}
	for _, post := range posts {
		if !post.Enabled {
			continue
		}
		visible["post"][post.ID] = true
		for _, tag := range post.Tags {
			visible["tag"][strings.ToLower(tag)] = true
		}
		for _, category := range post.Categories {
			visible["category"][strings.ToLower(category)] = true
		}
	}
	return visible
}

func (visible VisibleMenuTargets) Has(item MenuItem) bool {
	switch item.Type {
	case "home", "archive", "external":
		return true
	}
	return visible[item.Type][strings.ToLower(item.Target)]
}

// Author edits to titles and ordering should not force deletion of a withdrawn
// link. A new reference, however, must name a currently visible target.
func (visible VisibleMenuTargets) validateChanges(previous, next []Menu) error {
	type key struct{ menu, kind, target string }
	missing := map[key]int{}
	var visit func(string, []MenuItem, int) error
	visit = func(menu string, items []MenuItem, delta int) error {
		for _, item := range items {
			if !visible.Has(item) {
				k := key{menu, item.Type, item.Target}
				missing[k] += delta
				if missing[k] < 0 {
					return fmt.Errorf("%w：目标不存在或未上线", ErrInvalidMenu)
				}
			}
			if err := visit(menu, item.Children, delta); err != nil {
				return err
			}
		}
		return nil
	}
	for _, menu := range previous {
		_ = visit(menu.ID, menu.Items, 1)
	}
	for _, menu := range next {
		if err := visit(menu.ID, menu.Items, -1); err != nil {
			return err
		}
	}
	return nil
}

// Revision covers the site even for the first save, the configured theme and
// the effective one (possibly a fallback), plus its current location IDs.
func (s *Store) MenuRevision(blog *Blog, theme string, locations []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", s.dir, blog.MenuNonce, blog.PublicTheme, theme)
	_ = json.NewEncoder(h).Encode(locations)
	return hex.EncodeToString(h.Sum(nil))
}

// SetMenus replaces the ordered site menus and only this theme's bindings.
// The same write removes references to deleted menus from inactive themes.
func (s *Store) SetMenus(theme string, locations []string, revision string, menus []Menu, bindings map[string]string) error {
	if !templateThemeID.MatchString(theme) || len(locations) > MenuLimit || menus == nil || bindings == nil {
		return ErrInvalidMenu
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.MenuRevision(s.blog, theme, locations) {
		return ErrMenuConflict
	}
	ids, err := menuIDs(menus)
	if err != nil {
		return err
	}
	for key, id := range bindings {
		if !ValidMenuID(key) || !slices.Contains(locations, key) || !ids[id] {
			return fmt.Errorf("%w：位置未声明或菜单不存在", ErrInvalidMenu)
		}
	}
	visible := NewMenuTargets(s.blog.Pages, Published(s.articles))
	if err := visible.validateChanges(s.blog.Menus, menus); err != nil {
		return err
	}
	next := *s.blog
	next.Menus = cloneMenus(menus)
	next.MenuNonce = rand.Text()
	next.MenuBindings = cloneMenuBindings(s.blog.MenuBindings)
	if next.MenuBindings == nil {
		next.MenuBindings = make(map[string]map[string]string)
	}
	next.MenuBindings[theme] = maps.Clone(bindings)
	for id, m := range next.MenuBindings {
		maps.DeleteFunc(m, func(_ string, menu string) bool { return !ids[menu] })
		if len(m) == 0 {
			delete(next.MenuBindings, id)
		}
	}
	return s.persist(s.articles, &next, s.gitHead)
}
