package markdown

import (
	"errors"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Only literal scalar values below publicFields can cross the publication
// boundary. In particular, never decode a YAML mapping with aliases or merges.
var ErrPublicFields = errors.New("publicFields 无效：请检查字段名、类型、长度及封面授权")
var fieldName = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)

func ValidFieldName(id string) bool {
	switch id {
	case "constructor", "prototype", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable", "toLocaleString", "toString", "valueOf":
		return false
	}
	return fieldName.MatchString(id)
}

const maxContentFields = 128

func ValidContentFields(fields map[string]any) bool {
	if len(fields) > maxContentFields {
		return false
	}
	size := 0
	for k, v := range fields {
		if !ValidFieldName(k) {
			return false
		}
		switch x := v.(type) {
		case string:
			if !utf8.ValidString(x) || len(x) > 16<<10 {
				return false
			}
			size += len(x)
		case float64:
			if math.IsInf(x, 0) || math.IsNaN(x) {
				return false
			}
		case bool:
		default:
			return false
		}
	}
	return size <= 32<<10
}

func ValidPostFormat(value string) bool {
	switch value {
	case "standard", "image", "status", "aside", "video", "audio", "gallery", "quote", "link":
		return true
	}
	return false
}

func (m *PublicationFrontMatter) extractPublicFields(node *yaml.Node) error {
	if node == nil || node.Kind != yaml.MappingNode || node.Tag != "!!map" || len(node.Content) > 2*(maxContentFields+4) {
		return ErrPublicFields
	}
	seen := map[string]bool{}
	for i := 0; i < len(node.Content); i += 2 {
		key, v := node.Content[i], node.Content[i+1]
		id := key.Value
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !ValidFieldName(id) || seen[id] {
			return ErrPublicFields
		}
		seen[id] = true
		// The attachment grant is separate from URL and text fields. Use an
		// exact vault-relative file, never a wiki lookup or a basename search.
		if id == "cover" && v.Kind == yaml.MappingNode && v.Tag == "!!map" && len(v.Content) == 2 {
			k, name := v.Content[0], v.Content[1]
			if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || k.Value != "publishAttachment" || name.Kind != yaml.ScalarNode || name.Tag != "!!str" || name.Value == "" || len(name.Value) > 2048 {
				return ErrPublicFields
			}
			m.CoverAttachment = name.Value
			continue
		}
		if v.Kind != yaml.ScalarNode {
			return ErrPublicFields
		}
		switch id {
		case "summary":
			if v.Tag != "!!str" || len(v.Value) > 1024 {
				return ErrPublicFields
			}
			m.Summary = strings.TrimSpace(v.Value)
		case "format":
			if v.Tag != "!!str" || !ValidPostFormat(v.Value) {
				return ErrPublicFields
			}
			m.Format = v.Value
		case "sticky":
			if v.Tag != "!!bool" || v.Decode(&m.Sticky) != nil {
				return ErrPublicFields
			}
		case "cover":
			if v.Tag != "!!str" || len(v.Value) > 2048 {
				return ErrPublicFields
			}
			m.CoverURL = v.Value
		default:
			if m.Fields == nil {
				m.Fields = map[string]any{}
			}
			switch v.Tag {
			case "!!bool":
				var b bool
				if v.Decode(&b) != nil {
					return ErrPublicFields
				}
				m.Fields[id] = b
			case "!!int", "!!float":
				var n float64
				if v.Decode(&n) != nil {
					return ErrPublicFields
				}
				m.Fields[id] = n
			case "!!str":
				m.Fields[id] = v.Value
			default:
				return ErrPublicFields
			}
		}
	}
	if !ValidContentFields(m.Fields) {
		return ErrPublicFields
	}
	return nil
}
