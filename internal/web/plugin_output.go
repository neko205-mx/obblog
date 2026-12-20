package web

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"obblog/internal/publication"
)

const maxPluginCards = 50

type pluginCard struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Image string `json:"image"`
	Meta  string `json:"meta"`
}

type pluginCardsOutput struct {
	Items []pluginCard `json:"items"`
}

func validPluginCardText(value string, limit int) bool {
	return len(value) <= limit && strings.TrimSpace(value) != "" && !strings.ContainsFunc(value, unicode.IsControl)
}

// parsePluginCards validates the built-in cards.list output contract. Plugin
// output is untrusted data: unknown fields, missing items, oversized lists and
// unsafe links hide the component instead of reaching templates or JSON.
func parsePluginCards(raw json.RawMessage) ([]themeWidgetCard, error) {
	if len(raw) > maxPluginCardsOutput {
		return nil, errors.New("插件卡片数据超过 128 KiB")
	}
	var output pluginCardsOutput
	if err := decodeThemeJSON(raw, &output); err != nil {
		return nil, errors.New("插件卡片数据不是有效的 JSON 对象")
	}
	if output.Items == nil {
		return nil, errors.New("插件卡片数据缺少 items 数组")
	}
	if len(output.Items) > maxPluginCards {
		return nil, errors.New("插件卡片超过 50 条")
	}
	cards := make([]themeWidgetCard, 0, len(output.Items))
	for _, item := range output.Items {
		title := strings.TrimSpace(item.Title)
		meta := strings.TrimSpace(item.Meta)
		if !validPluginCardText(title, 200) || len(title) > 200 {
			return nil, errors.New("插件卡片标题无效或超过 200 字节")
		}
		if meta != "" && (len(meta) > 500 || strings.ContainsFunc(meta, unicode.IsControl)) {
			return nil, errors.New("插件卡片说明无效或超过 500 字节")
		}
		if item.URL != "" && !publication.ValidLink(item.URL, true) {
			return nil, errors.New("插件卡片链接无效")
		}
		if item.Image != "" && !publication.ValidLink(item.Image, false) && !publication.ValidSiteMediaURL(item.Image) {
			return nil, errors.New("插件卡片图片地址无效")
		}
		cards = append(cards, themeWidgetCard{Title: title, URL: item.URL, Image: item.Image, Meta: meta})
	}
	return cards, nil
}

// validatePluginObjectOutput validates a bounded JSON object result used by
// json.read API endpoints and event handlers. It never accepts null, duplicate
// keys, unknown nesting tricks or non-object top-level data.
func validatePluginObjectOutput(raw json.RawMessage, limit int) error {
	if len(raw) == 0 || len(raw) > limit {
		return errors.New("插件返回的 JSON 数据为空或超过大小限制")
	}
	var object map[string]any
	if err := decodeThemeJSON(raw, &object); err != nil {
		return errors.New("插件返回的数据不是有效的 JSON 对象")
	}
	if object == nil {
		return errors.New("插件返回的数据不是 JSON 对象")
	}
	return nil
}
