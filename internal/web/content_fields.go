package web

import (
	"errors"
	"fmt"
	"net/http"

	"obblog/internal/markdown"
	"obblog/internal/publication"
)

// Content fields are scalars; they never resolve local paths. A theme asset
// belongs in settings or {{asset}}, not in a publisher's metadata.
type contentFields []themeSettingsField

func (fields contentFields) validate(post bool) error {
	defaults := make(map[string]any)
	for i := range fields {
		f := &fields[i]
		if _, exists := defaults[f.ID]; exists {
			return fmt.Errorf("重复的内容字段 %q", f.ID)
		}
		if post && (f.ID == "cover" || f.ID == "sticky" || f.ID == "format" || f.ID == "summary") {
			return fmt.Errorf("内容字段 %q 与标准字段冲突", f.ID)
		}
		if err := f.validate(nil, true); err != nil {
			return fmt.Errorf("内容字段 %q：%w", f.ID, err)
		}
		defaults[f.ID] = f.Default
	}
	if !markdown.ValidContentFields(defaults) {
		return markdown.ErrPublicFields
	}
	return nil
}

// A declaration cannot pull a value from private metadata. Different themes
// may have incompatible types: project only compatible values, never coerce.
func (fields contentFields) project(source map[string]any) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		out[f.ID] = f.Default
		if value, ok := source[f.ID]; ok {
			if _, public, err := f.resolveValue(nil, "", value, nil); err == nil {
				out[f.ID] = public
			}
		}
	}
	return out
}

func (a *App) checkMedia(fields []themeSettingsField, values map[string]any) error {
	for _, f := range fields {
		switch f.Type {
		case "image":
			v, _ := values[f.ID].(string)
			if publication.ValidSiteMediaURL(v) && (a.publications == nil || !a.publications.HasSiteMedia(v)) {
				return fmt.Errorf("字段 %q 的站点图片不可用", f.ID)
			}
		case "repeater":
			rows, _ := values[f.ID].([]any)
			for _, row := range rows {
				if err := a.checkMedia(f.Fields, row.(map[string]any)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (a *App) pageFieldsInput(w http.ResponseWriter, theme publicTheme, input *publication.PageInput) bool {
	if input.Fields == nil && input.FieldTheme == "" {
		return true
	}
	if input.FieldTheme != theme.info.ID {
		fail(w, http.StatusConflict, "主题已变更，请重新打开页面")
		return false
	}
	fields := theme.fieldsFor(input.Template)
	if input.Fields == nil || len(fields) == 0 {
		fail(w, 400, "无效的页面字段")
		return false
	}
	values, _, err := resolveThemeFields(nil, theme.info.ID, fields, input.Fields, nil)
	if err == nil && !markdown.ValidContentFields(values) {
		err = markdown.ErrPublicFields
	}
	if err == nil {
		err = a.checkMedia(fields, values)
	}
	if err != nil {
		fail(w, 400, err.Error())
		return false
	}
	input.Fields = values
	return true
}

func (t publicTheme) pageDetail(p publication.BlogPage) pageDetail {
	return pageDetail{PageSummary: p.Summary(), Source: p.Source, FieldTheme: t.info.ID, Fields: t.fieldsFor(p.Template).project(p.ThemeFields[t.info.ID])}
}

func (t publicTheme) publicPage(p *publication.BlogPage) themePage {
	return themePage{Title: p.Title, URL: publication.PageURL(p.Slug), Template: p.Template, UpdatedAt: p.UpdatedAt, Fields: t.fieldsFor(p.Template).project(p.ThemeFields[t.info.ID])}
}

func failPublicMetadata(w http.ResponseWriter, err error) bool {
	if errors.Is(err, publication.ErrCover) || errors.Is(err, markdown.ErrPublicFields) {
		fail(w, 400, err.Error())
		return true
	}
	return false
}
