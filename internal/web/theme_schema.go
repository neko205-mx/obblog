package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type themeSettingsSchema struct {
	Groups []themeSettingsGroup `json:"groups"`
}

type themeSettingsGroup struct {
	ID     string               `json:"id"`
	Title  string               `json:"title"`
	Fields []themeSettingsField `json:"fields"`
}

type themeSettingsField struct {
	ID          string                `json:"id"`
	Label       string                `json:"label"`
	Type        string                `json:"type"`
	Default     any                   `json:"default"`
	Description string                `json:"description,omitempty"`
	Choices     []themeSettingsChoice `json:"choices,omitempty"`
	Min         *float64              `json:"min,omitempty"`
	Max         *float64              `json:"max,omitempty"`
	MaxItems    *int                  `json:"maxItems,omitempty"`
	Fields      []themeSettingsField  `json:"fields,omitempty"`
}

type themeSettingsChoice struct {
	Value *string `json:"value"` // An explicit empty string is a valid choice.
	Label string  `json:"label"`
}

// The manifest and settings declarations are authored files. Don't let a second
// key override an earlier one or null silently turn into a Go zero value.
func decodeThemeJSON(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errors.New("主题 JSON 必须是 UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if err := checkThemeJSONValue(d, 0); err != nil {
		return fmt.Errorf("主题 JSON 无效：%w", err)
	}
	if len(bytes.Trim(data[d.InputOffset():], " \t\r\n")) != 0 {
		return errors.New("主题 JSON 后存在多余内容")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return fmt.Errorf("主题 JSON 声明无效：%w", err)
	}
	return nil
}

func checkThemeJSONValue(d *json.Decoder, depth int) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == nil {
		return errors.New("不允许 null")
	}
	if token != json.Delim('{') && token != json.Delim('[') {
		return nil
	}
	if depth >= 16 {
		return errors.New("嵌套超过 16 层")
	}
	seen := map[string]bool{}
	for d.More() {
		if token == json.Delim('{') {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return fmt.Errorf("无效或重复的键 %q", name)
			}
			seen[name] = true
		}
		if err := checkThemeJSONValue(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

var themeSettingID = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)
var themeSettingColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func validThemeSettingID(id string) bool {
	// IDs become object properties in the admin form and keys in Go templates.
	switch id {
	case "constructor", "prototype", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable", "toLocaleString", "toString", "valueOf":
		return false
	}
	return themeSettingID.MatchString(id)
}

func validThemeLabel(label string) bool {
	return strings.TrimSpace(label) != "" && len(label) <= 120
}

func loadThemeSettingsSchema(root *os.Root, name string) (themeSettingsSchema, error) {
	var empty themeSettingsSchema
	if root == nil || !fs.ValidPath(name) || !themeAssetPath.MatchString(name) || strings.Contains(name, "/.") || path.Ext(name) != ".json" {
		return empty, errors.New("主题设置声明必须是主题目录内的 .json 文件")
	}
	raw, err := readThemeFile(root, name, 128<<10)
	if err != nil {
		return empty, err
	}
	return parseThemeSettingsSchema(root, raw)
}

func parseThemeSettingsSchema(root *os.Root, data []byte) (themeSettingsSchema, error) {
	var empty, schema themeSettingsSchema
	if len(data) > 128<<10 {
		return empty, errors.New("主题设置声明不能超过 128 KiB")
	}
	if err := decodeThemeJSON(data, &schema); err != nil {
		return empty, err
	}
	if schema.Groups == nil || len(schema.Groups) > 16 {
		return empty, errors.New("主题设置 groups 必须是最多 16 项的数组")
	}
	groups := map[string]bool{}
	defaults := map[string]any{}
	total := 0
	for _, group := range schema.Groups {
		if !validThemeSettingID(group.ID) || groups[group.ID] || !validThemeLabel(group.Title) || len(group.Fields) == 0 {
			return empty, fmt.Errorf("无效或重复的主题设置组 %q", group.ID)
		}
		groups[group.ID] = true
		for i := range group.Fields {
			f := &group.Fields[i]
			total += 1 + len(f.Fields)
			if total > 128 {
				return empty, errors.New("主题设置最多可声明 128 个字段（含子字段）")
			}
			if _, exists := defaults[f.ID]; exists {
				return empty, fmt.Errorf("重复的主题设置字段 %q", f.ID)
			}
			if err := f.validate(root, false); err != nil {
				return empty, fmt.Errorf("主题设置字段 %q：%w", f.ID, err)
			}
			defaults[f.ID] = f.Default
		}
	}
	if err := checkThemeValuesSize(defaults); err != nil {
		return empty, err
	}
	return schema, nil
}

func (f *themeSettingsField) validate(root *os.Root, child bool) error {
	if !validThemeSettingID(f.ID) || !validThemeLabel(f.Label) || len(f.Description) > 1000 || f.Default == nil {
		return errors.New("请检查 id、label、description 和必填的 default")
	}
	if f.Type != "number" && (f.Min != nil || f.Max != nil) || f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		return errors.New("min 和 max 只适用于数字，且 min 不能大于 max")
	}
	if f.Type == "select" {
		if len(f.Choices) == 0 || len(f.Choices) > 64 {
			return errors.New("select 需提供 1–64 个选项")
		}
		seen := map[string]bool{}
		for _, c := range f.Choices {
			if c.Value == nil || len(*c.Value) > 256 || seen[*c.Value] || !validThemeLabel(c.Label) {
				return errors.New("无效或重复的选项")
			}
			seen[*c.Value] = true
		}
	} else if f.Choices != nil {
		return errors.New("choices 只适用于 select")
	}
	if f.Type == "repeater" {
		if child || f.MaxItems == nil || *f.MaxItems < 1 || *f.MaxItems > 24 || len(f.Fields) == 0 || len(f.Fields) > 16 {
			return errors.New("重复组不可嵌套，需提供 1–16 个子字段及 1–24 的 maxItems")
		}
		seen := map[string]bool{}
		for i := range f.Fields {
			item := &f.Fields[i]
			if seen[item.ID] {
				return fmt.Errorf("重复的子字段 %q", item.ID)
			}
			seen[item.ID] = true
			if err := item.validate(root, true); err != nil {
				return fmt.Errorf("子字段 %q：%w", item.ID, err)
			}
		}
	} else if f.Fields != nil || f.MaxItems != nil {
		return errors.New("fields 和 maxItems 只适用于 repeater")
	}
	// Normalize partial default rows in the declaration sent to the editor.
	value, _, err := f.resolveValue(root, "", f.Default)
	if err != nil {
		return fmt.Errorf("默认值无效：%w", err)
	}
	f.Default = value
	return nil
}

func checkThemeValuesSize(values map[string]any) error {
	raw, err := json.Marshal(values)
	if err != nil || len(raw) > 256<<10 {
		return errors.New("补全后的主题设置不能超过 256 KiB")
	}
	return nil
}

// resolve returns independent editable and public values. Neither is allowed
// to alias a submitted row or a default row held by the loaded theme.
func (s themeSettingsSchema) resolve(root *os.Root, id string, input map[string]any) (values, options map[string]any, err error) {
	var fields []themeSettingsField
	for _, group := range s.Groups {
		fields = append(fields, group.Fields...)
	}
	values, options, err = resolveThemeFields(root, id, fields, input)
	if err != nil {
		return nil, nil, err
	}
	if err := checkThemeValuesSize(values); err != nil {
		return nil, nil, err
	}
	return values, options, nil
}

func resolveThemeFields(root *os.Root, id string, fields []themeSettingsField, input map[string]any) (map[string]any, map[string]any, error) {
	values, options := map[string]any{}, map[string]any{}
	for _, f := range fields {
		v, exists := input[f.ID]
		if !exists {
			v = f.Default
		}
		value, option, err := f.resolveValue(root, id, v)
		if err != nil {
			return nil, nil, fmt.Errorf("字段 %q：%w", f.ID, err)
		}
		values[f.ID], options[f.ID] = value, option
	}
	for key := range input {
		if _, known := values[key]; !known {
			return nil, nil, fmt.Errorf("未知主题设置字段 %q", key)
		}
	}
	return values, options, nil
}

func (f themeSettingsField) resolveValue(root *os.Root, id string, v any) (any, any, error) {
	s, isString := v.(string)
	if isString && !utf8.ValidString(s) {
		return nil, nil, errors.New("设置值必须是 UTF-8")
	}
	valid := false
	switch f.Type {
	case "boolean":
		_, valid = v.(bool)
	case "number":
		n, ok := v.(float64)
		valid = ok && !math.IsNaN(n) && !math.IsInf(n, 0) && (f.Min == nil || n >= *f.Min) && (f.Max == nil || n <= *f.Max)
	case "text":
		valid = isString && len(s) <= 1024
	case "textarea":
		valid = isString && len(s) <= 16<<10
	case "select":
		for _, c := range f.Choices {
			if isString && c.Value != nil && *c.Value == s {
				valid = true
				break
			}
		}
	case "color":
		valid = isString && themeSettingColor.MatchString(s)
	case "url", "image":
		valid = isString && len(s) <= 2048 && (s == "" || validThemeLink(s, f.Type == "url"))
		if f.Type == "image" && !valid && root != nil && strings.HasPrefix(themeAssetType(s), "image/") {
			file, err := openThemeFile(root, "assets/"+s)
			if err != nil {
				return nil, nil, errors.New("主题图片不可用")
			}
			file.Close()
			if id == "" { // Checking a default before the theme is bound.
				return s, s, nil
			}
			if !publicThemeID.MatchString(id) {
				return nil, nil, errors.New("无效的主题 ID")
			}
			return s, "/theme-assets/" + id + "/" + s, nil
		}
	case "repeater":
		rows, ok := v.([]any)
		if !ok || rows == nil || f.MaxItems == nil || len(rows) > *f.MaxItems {
			return nil, nil, errors.New("重复组必须是未超过 maxItems 的数组")
		}
		values, options := make([]any, len(rows)), make([]any, len(rows))
		for i, row := range rows {
			obj, ok := row.(map[string]any)
			if !ok || obj == nil {
				return nil, nil, fmt.Errorf("第 %d 行必须是对象", i+1)
			}
			var err error
			values[i], options[i], err = resolveThemeFields(root, id, f.Fields, obj)
			if err != nil {
				return nil, nil, fmt.Errorf("第 %d 行：%w", i+1, err)
			}
		}
		return values, options, nil
	default:
		return nil, nil, fmt.Errorf("不支持的字段类型 %q", f.Type)
	}
	if !valid {
		return nil, nil, fmt.Errorf("不符合 %s 的类型、范围或格式要求", f.Type)
	}
	return v, v, nil
}

func validThemeLink(s string, allowLocal bool) bool {
	if strings.Contains(s, `\`) || strings.IndexFunc(s, unicode.IsSpace) >= 0 || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || strings.Contains(u.Path, `\`) || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return false
	}
	if allowLocal && strings.HasPrefix(s, "/") {
		return !strings.HasPrefix(s, "//") && !strings.HasPrefix(u.Path, "//")
	}
	if u.Scheme != "https" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		return err == nil && n > 0 && n <= 65535
	}
	return true
}
