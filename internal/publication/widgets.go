package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	widgetsFile          = "widgets.json"
	MaxWidgetAreas       = 32
	MaxWidgetsPerArea    = 8
	MaxWidgetsTotal      = 64
	maxWidgetsFileSize   = 512 << 10
	maxWidgetSettingsLen = 64 << 10
	MaxWidgetTitleBytes  = 120
)

var (
	ErrWidgetsConflict = errors.New("小工具配置已更改，请重新读取后再保存")
	ErrWidgetsTooLarge = errors.New("小工具配置超过 512 KiB")
	ErrInvalidWidgets  = errors.New("无效的小工具配置")
	widgetAreaPattern  = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+){0,3}$`)
	widgetIDPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

// WidgetInstance is one site-owned widget placed in a theme slot. Theme
// declarations decide the available areas and layouts; this record keeps the
// site's composition independent of the currently active theme.
type WidgetInstance struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Title    string         `json:"title"`
	Settings map[string]any `json:"settings"`
}

type widgetsRecord struct {
	Version int                         `json:"version"`
	Nonce   string                      `json:"nonce"`
	Areas   map[string][]WidgetInstance `json:"areas"`
}

func ValidWidgetArea(id string) bool { return widgetAreaPattern.MatchString(id) }

// Both the persisted type and manifest refer to the same capability ID.
func ValidCapabilityID(id string) bool {
	first, second, dotted := strings.Cut(id, ".")
	return ValidPluginID(first) && (!dotted || ValidPluginID(second))
}

func PluginWidgetType(typ string) (string, string, bool) {
	rest, ok := strings.CutPrefix(typ, "plugin:")
	if !ok {
		return "", "", false
	}
	id, cap, sep := strings.Cut(rest, ":")
	return id, cap, sep && ValidPluginID(id) && ValidCapabilityID(cap)
}

func validateWidgetAreas(areas map[string][]WidgetInstance) error {
	if areas == nil || len(areas) > MaxWidgetAreas {
		return fmt.Errorf("%w：区域数量无效", ErrInvalidWidgets)
	}
	ids := map[string]bool{}
	total := 0
	for area, list := range areas {
		if !ValidWidgetArea(area) || list == nil || len(list) > MaxWidgetsPerArea {
			return fmt.Errorf("%w：区域 %q 无效或组件过多", ErrInvalidWidgets, area)
		}
		total += len(list)
		for _, item := range list {
			_, _, plugin := PluginWidgetType(item.Type)
			if !widgetIDPattern.MatchString(item.ID) || ids[item.ID] || (!plugin && !ValidPluginID(item.Type)) || len(item.Title) > MaxWidgetTitleBytes || !utf8.ValidString(item.Title) || item.Settings == nil {
				return fmt.Errorf("%w：组件 %q 无效", ErrInvalidWidgets, item.ID)
			}
			ids[item.ID] = true
			raw, err := json.Marshal(item.Settings)
			if err != nil || len(raw) > maxWidgetSettingsLen {
				return fmt.Errorf("%w：组件 %q 设置无效或过大", ErrInvalidWidgets, item.ID)
			}
		}
	}
	if total > MaxWidgetsTotal {
		return fmt.Errorf("%w：组件总数超过限制", ErrInvalidWidgets)
	}
	return nil
}

func (s *Store) readWidgets() (widgetsRecord, error) {
	var state widgetsRecord
	found, err := s.readState(widgetsFile, &state, &state.Version)
	if err != nil {
		return widgetsRecord{}, err
	}
	if found {
		if state.Nonce == "" || state.Areas == nil || validateWidgetAreas(state.Areas) != nil {
			return widgetsRecord{}, fmt.Errorf("%w：%s 缺少修订号或小工具记录无效", ErrInvalidStore, widgetsFile)
		}
	}
	return state, nil
}

func (s *Store) widgetsRevision(state widgetsRecord) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", s.dir)
	_ = json.NewEncoder(h).Encode(state)
	return hex.EncodeToString(h.Sum(nil))
}

// Each read decodes a fresh, caller-owned snapshot. Rendering does not need
// the editor's revision hash or a second deep copy of all settings.
func (s *Store) WidgetSnapshot() (map[string][]WidgetInstance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := s.readWidgets()
	return state.Areas, err
}

func (s *Store) Widgets() (map[string][]WidgetInstance, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	state, err := s.readWidgets()
	if err != nil {
		return nil, "", err
	}
	if state.Areas == nil {
		return map[string][]WidgetInstance{}, s.widgetsRevision(state), nil
	}
	return state.Areas, s.widgetsRevision(state), nil
}

// SetWidgets only stores nonempty areas. The configured theme and composition
// are checked together with the replacement under the theme writer's lock.
func (s *Store) SetWidgets(revision, active string, areas map[string][]WidgetInstance) (string, error) {
	if areas == nil {
		return "", ErrInvalidWidgets
	}
	nonempty := make(map[string][]WidgetInstance)
	for id, list := range areas {
		if !ValidWidgetArea(id) || list == nil {
			return "", ErrInvalidWidgets
		}
		if len(list) > 0 {
			nonempty[id] = list
		}
	}
	if err := validateWidgetAreas(nonempty); err != nil {
		return "", err
	}
	state := widgetsRecord{Version: schemaVersion, Nonce: rand.Text(), Areas: nonempty}
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > maxWidgetsFileSize {
		return "", ErrWidgetsTooLarge
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.readWidgets()
	if err != nil {
		return "", err
	}
	if s.blog.PublicTheme != active || s.widgetsRevision(current) != revision {
		return "", ErrWidgetsConflict
	}
	if err := s.writeState(widgetsFile, state); err != nil {
		return "", err
	}
	return s.widgetsRevision(state), nil
}
