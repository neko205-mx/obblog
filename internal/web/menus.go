package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"obblog/internal/publication"
)

type menuLocation struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func validateMenuLocations(locations []menuLocation) error {
	if len(locations) > publication.MenuLimit {
		return fmt.Errorf("最多可声明 %d 个菜单位置", publication.MenuLimit)
	}
	seen := make(map[string]bool, len(locations))
	for _, location := range locations {
		if !publication.ValidMenuID(location.ID) || !publication.ValidMenuLabel(location.Label) || seen[location.ID] {
			return fmt.Errorf("无效或重复的菜单位置 %q", location.ID)
		}
		seen[location.ID] = true
	}
	return nil
}

type themeMenuItem struct {
	Title    string          `json:"title"`
	URL      string          `json:"url"`
	Children []themeMenuItem `json:"children"`
}

func publicMenuItems(items []publication.MenuItem, visible publication.VisibleMenuTargets) []themeMenuItem {
	out := make([]themeMenuItem, 0, len(items))
	for _, item := range items {
		// An unavailable parent hides its subtree, never promote its children.
		if !visible.Has(item) {
			continue
		}
		var href string
		switch item.Type {
		case "home":
			href = "/"
		case "archive":
			href = archivePath
		case "post":
			href = publication.URL(item.Target)
		case "page":
			href = publication.PageURL(item.Target)
		case "category":
			href = postQuery{Category: item.Target}.link(archivePath, 1)
		case "tag":
			href = postQuery{Tag: item.Target}.link(archivePath, 1)
		case "external":
			href = item.Target
		default:
			continue
		}
		out = append(out, themeMenuItem{Title: item.Title, URL: href, Children: publicMenuItems(item.Children, visible)})
	}
	return out
}

func pageLinks(pages []*publication.BlogPage) []themeMenuItem {
	items := make([]themeMenuItem, 0, len(pages))
	for _, page := range pages {
		items = append(items, themeMenuItem{Title: page.Title, URL: publication.PageURL(page.Slug), Children: []themeMenuItem{}})
	}
	return items
}

func (t publicTheme) resolveMenus(q *PublicQuery) map[string][]themeMenuItem {
	result := make(map[string][]themeMenuItem, len(t.menus))
	bindings := q.blog.MenuBindings[t.info.ID]
	var visible publication.VisibleMenuTargets
	for _, location := range t.menus {
		items := []themeMenuItem{}
		if id := bindings[location.ID]; id != "" {
			if visible == nil {
				visible = publication.NewMenuTargets(q.blog.Pages, q.posts)
			}
			for _, menu := range q.blog.Menus {
				if menu.ID == id {
					items = publicMenuItems(menu.Items, visible)
					break
				}
			}
		} else if location.ID == "primary" {
			items = pageLinks(q.blog.Pages)
		}
		result[location.ID] = items
	}
	return result
}

func (a *App) publicMenu(w http.ResponseWriter, r *http.Request) {
	q := a.publicQuery()
	t := a.publicThemeFor(q.blog.PublicTheme)
	items, ok := t.resolveMenus(q)[r.PathValue("id")]
	if !ok {
		fail(w, http.StatusNotFound, "当前主题没有该菜单位置")
		return
	}
	respond(w, map[string]any{"items": items})
}

type menuChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

func menuChoices(q *PublicQuery) map[string][]menuChoice {
	choices := map[string][]menuChoice{"post": {}, "page": {}, "category": {}, "tag": {}}
	for _, post := range q.posts {
		choices["post"] = append(choices["post"], menuChoice{post.ID, post.Title})
	}
	for _, page := range q.blog.Pages {
		choices["page"] = append(choices["page"], menuChoice{page.Slug, page.Title})
	}
	archive := q.archive(postQuery{})
	for _, category := range archive.Categories {
		choices["category"] = append(choices["category"], menuChoice{category.Name, category.Name})
	}
	for _, tag := range archive.Tags {
		choices["tag"] = append(choices["tag"], menuChoice{tag.Name, tag.Name})
	}
	return choices
}

type menuUpdate struct {
	Revision string             `json:"revision"`
	Theme    string             `json:"theme"`
	Menus    []publication.Menu `json:"menus"`
	Bindings map[string]string  `json:"bindings"`
}

func (a *App) menuSettings(w http.ResponseWriter, r *http.Request) {
	q := a.publicQuery()
	t := a.publicThemeFor(q.blog.PublicTheme)
	ids := make([]string, len(t.menus))
	for i, location := range t.menus {
		ids[i] = location.ID
	}
	if r.Method == http.MethodPut {
		var body json.RawMessage
		if !decodeSettingsJSON(w, r, &body, 4<<20, "无效的菜单设置") {
			return
		}
		var input menuUpdate
		if decodeThemeJSON(body, &input) != nil || input.Revision == "" || input.Theme == "" {
			fail(w, 400, "请提供菜单、位置绑定、主题和修订号")
			return
		}
		if input.Theme != t.info.ID {
			fail(w, http.StatusConflict, publication.ErrMenuConflict.Error())
			return
		}
		err := a.publications.SetMenus(input.Theme, ids, input.Revision, input.Menus, input.Bindings)
		switch {
		case errors.Is(err, publication.ErrMenuConflict):
			fail(w, http.StatusConflict, err.Error())
			return
		case errors.Is(err, publication.ErrInvalidMenu):
			fail(w, http.StatusBadRequest, err.Error())
			return
		case err != nil:
			log.Printf("save menus: %v", err)
			fail(w, 500, "菜单保存失败，请检查磁盘空间与目录权限")
			return
		}
		q = a.publicQuery()
	}
	bindings := map[string]string{}
	for _, location := range ids {
		if id := q.blog.MenuBindings[t.info.ID][location]; id != "" {
			bindings[location] = id
		}
	}
	respond(w, map[string]any{
		"revision": a.publications.MenuRevision(q.blog, t.info.ID, ids), "theme": t.info.ID,
		"locations": append([]menuLocation{}, t.menus...), "menus": append([]publication.Menu{}, q.blog.Menus...),
		"bindings": bindings, "targets": menuChoices(q),
		"limits": map[string]int{
			"menus": publication.MenuLimit, "locations": publication.MenuLimit,
			"items": publication.MenuItemLimit, "depth": publication.MenuDepthLimit,
		},
	})
}
