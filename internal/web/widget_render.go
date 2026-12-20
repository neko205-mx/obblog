package web

import (
	"context"
	"errors"
	"html/template"
	"strings"
	"sync"
	"time"

	"obblog/internal/publication"
)

const defaultPluginRenderBudget = 5 * time.Second

// One resolver follows the request through fragments and fallback layouts.
// Cache empty and failed slots as well as successful ones; neither scanning
// templates nor loading a page that uses no slots should open widget files.
type widgetResolver struct {
	app         *App
	q           *PublicQuery
	areas       map[string]bool
	cache       map[string][]themeWidget
	snapshot    func() (map[string][]publication.WidgetInstance, error)
	catalog     func() ([]pluginEntry, error)
	live        bool
	deadline    time.Time
	pluginCalls int
}

func areaSet(areas []widgetArea) map[string]bool {
	set := make(map[string]bool, len(areas))
	for _, a := range areas {
		set[a.ID] = true
	}
	return set
}

func (a *App) widgetSlots(q *PublicQuery, areas []widgetArea, preview bool) *widgetResolver {
	if len(areas) == 0 || a.publications == nil {
		return nil
	}
	return &widgetResolver{app: a, q: q, areas: areaSet(areas), cache: map[string][]themeWidget{},
		snapshot: sync.OnceValues(a.publications.WidgetSnapshot), catalog: sync.OnceValues(a.pluginCatalog),
		live: !preview, deadline: time.Now().Add(a.pluginRenderBudget)}
}

func (r *widgetResolver) slot(name string) []themeWidget {
	if result, ok := r.cache[name]; ok {
		return result
	}
	if !r.areas[name] {
		return nil
	}
	var result []themeWidget
	if stored, err := r.snapshot(); err == nil {
		for _, item := range stored[name] {
			if widget, err := r.renderWidget(item); err == nil {
				result = append(result, widget)
			}
		}
	}
	r.cache[name] = result
	return result
}

func (r *widgetResolver) pluginWidget(item publication.WidgetInstance, title, id, capID string) (themeWidget, error) {
	if !r.live || r.q.ctx.Err() != nil {
		return themeWidget{}, context.Canceled
	}
	if r.pluginCalls >= maxPluginWidgetCalls || !time.Now().Before(r.deadline) {
		r.app.widgetDiagnostic(item.ID, "本页插件调用次数或时间已用完")
		return themeWidget{}, errors.New("本页插件预算已用完")
	}
	entries, err := r.catalog()
	if err != nil {
		return themeWidget{}, err
	}
	for _, entry := range entries {
		if entry.ID != id || entry.Error != "" {
			continue
		}
		capability, ok := entry.Manifest.capability(capID)
		if !ok || capability.Kind != pluginKindCards {
			break
		}
		settings, err := (widgetTypeDef{Fields: capability.Input}).resolve(item.Settings)
		if err != nil {
			return themeWidget{}, err
		}
		if err = r.app.checkMedia(capability.Input, settings); err != nil {
			return themeWidget{}, err
		}
		ctx, cancel := context.WithDeadline(r.q.ctx, r.deadline)
		defer cancel()
		if err := ctx.Err(); err != nil {
			return themeWidget{}, err
		}
		r.pluginCalls++
		raw, err := r.app.callPlugin(ctx, entry, capability, settings)
		if err != nil {
			// Never echo an RPC error (which can contain arbitrary plugin data) to
			// the widget editor, or report visitor cancellation as a broken card.
			if r.q.ctx.Err() == nil {
				r.app.widgetDiagnostic(item.ID, "最近一次公开调用失败，请检查插件状态和数据来源")
			}
			return themeWidget{}, err
		}
		cards, err := parsePluginCards(raw)
		if err != nil {
			r.app.notePluginError(id, err.Error())
			r.app.widgetDiagnostic(item.ID, err.Error())
			return themeWidget{}, err
		}
		r.app.widgetDiagnostic(item.ID, "")
		return themeWidget{ID: item.ID, Type: item.Type, Title: title, Cards: cards}, nil
	}
	return themeWidget{}, errors.New("插件未提供该卡片能力")
}

func (a *App) widgetDiagnostic(id, message string) {
	a.pluginMu.Lock()
	defer a.pluginMu.Unlock()
	if message == "" {
		delete(a.widgetErrors, id)
		return
	}
	if len(a.widgetErrors) >= publication.MaxWidgetsTotal {
		clear(a.widgetErrors)
	}
	a.widgetErrors[id] = message
}

// renderWidget reuses PublicQuery so widget queries share visible content and
// cached results. Auxiliary widget queries use their own bounded budget.
func (r *widgetResolver) renderWidget(instance publication.WidgetInstance) (themeWidget, error) {
	title, err := normalizeWidgetTitle(instance.Title)
	if err != nil {
		return themeWidget{}, err
	}
	q := r.q
	if pluginID, capabilityID, ok := publication.PluginWidgetType(instance.Type); ok {
		return r.pluginWidget(instance, title, pluginID, capabilityID)
	}
	def, ok := widgetTypeFromCatalog(publicWidgetTypes, instance.Type)
	if !ok {
		return themeWidget{}, errors.New("组件类型或标识无效")
	}
	settings, err := def.resolve(instance.Settings)
	if err != nil {
		return themeWidget{}, err
	}
	widget := themeWidget{ID: instance.ID, Type: instance.Type, Title: title}
	switch instance.Type {
	case "author":
		name, _ := settings["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			name = q.blog.Author
		}
		bio, _ := settings["bio"].(string)
		avatar, _ := settings["avatar"].(string)
		link, _ := settings["link"].(string)
		author := &themeWidgetAuthor{Name: name, AvatarURL: avatar, URL: link}
		if strings.TrimSpace(bio) != "" {
			rendered, err := q.renderStandalone(bio, "")
			if err != nil {
				return themeWidget{}, errors.New("作者简介无法渲染")
			}
			author.Bio = template.HTML(strings.TrimSpace(rendered.HTML))
		}
		widget.Author = author
	case "recent-posts":
		count := int(settings["count"].(float64))
		result, err := q.widgetList(postQuery{Page: 1, Limit: count, OrderBy: "published", Order: "desc", recent: true})
		if err != nil {
			return themeWidget{}, err
		}
		widget.Posts = result.Items
		widget.ShowDate, _ = settings["showDate"].(bool)
	case "tag-cloud", "categories":
		category := instance.Type == "categories"
		limit := int(settings["limit"].(float64))
		list := q.termCloud(category)
		if limit < len(list) {
			list = list[:limit]
		}
		if category {
			widget.Categories = list
		} else {
			widget.Tags = list
		}
		widget.ShowCount, _ = settings["showCount"].(bool)
	default:
		return themeWidget{}, errors.New("未知组件类型")
	}
	return widget, nil
}
