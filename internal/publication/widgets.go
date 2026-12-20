package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"unicode/utf8"
)

const (
	widgetsFile          = "widgets.json"
	MaxWidgetAreas       = 32
	MaxWidgetsPerArea    = 8
	MaxWidgetsTotal      = 64
	maxWidgetsFileSize   = 512 << 10
	maxWidgetSettingsLen = 64 << 10
)

var (
	ErrWidgetsConflict = errors.New("小工具配置已更改，请重新读取后再保存")
	ErrWidgetsTooLarge = errors.New("小工具配置超过 512 KiB")
	ErrInvalidWidgets  = errors.New("无效的小工具配置")
	widgetAreaPattern  = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[.-][a-z0-9]+){0,3}$`)
	// Built-in types are lowercase hyphenated names. Plugin widget types add
	// the plugin and capability IDs in the host-owned "plugin:" namespace.
	widgetTypePattern = regexp.MustCompile(`^(?:[a-z][a-z0-9-]{0,31}|plugin:[a-z][a-z0-9-]{0,31}:[a-z][a-z0-9-]{0,31}(?:\.[a-z][a-z0-9-]{0,31})?)$`)
	widgetIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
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

func cloneWidgetAreas(source map[string][]WidgetInstance) map[string][]WidgetInstance {
	if source == nil {
		return nil
	}
	out := make(map[string][]WidgetInstance, len(source))
	for area, list := range source {
		copied := make([]WidgetInstance, len(list))
		for i, item := range list {
			copied[i] = WidgetInstance{ID: item.ID, Type: item.Type, Title: item.Title, Settings: maps.Clone(item.Settings)}
		}
		out[area] = copied
	}
	return out
}

func validateWidgetAreas(areas map[string][]WidgetInstance) error {
	if areas == nil || len(areas) > MaxWidgetAreas {
		return fmt.Errorf("%w：区域数量无效", ErrInvalidWidgets)
	}
	ids := map[string]bool{}
	total := 0
	for area, list := range areas {
		if !widgetAreaPattern.MatchString(area) || len(list) > MaxWidgetsPerArea {
			return fmt.Errorf("%w：区域 %q 无效或组件过多", ErrInvalidWidgets, area)
		}
		total += len(list)
		for _, item := range list {
			if !widgetIDPattern.MatchString(item.ID) || ids[item.ID] || !widgetTypePattern.MatchString(item.Type) || len(item.Title) > 120 || !utf8.ValidString(item.Title) || item.Settings == nil {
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

func (s *Store) readWidgets() (map[string][]WidgetInstance, string, error) {
	var state widgetsRecord
	found, err := s.readState(widgetsFile, &state, &state.Version)
	if err != nil {
		return nil, "", err
	}
	if found {
		if state.Nonce == "" || state.Areas == nil || validateWidgetAreas(state.Areas) != nil {
			return nil, "", fmt.Errorf("%w：%s 缺少修订号或小工具记录无效", ErrInvalidStore, widgetsFile)
		}
	}
	return cloneWidgetAreas(state.Areas), s.widgetsRevision(state), nil
}

func (s *Store) widgetsRevision(state widgetsRecord) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", s.dir)
	_ = json.NewEncoder(h).Encode(state)
	return hex.EncodeToString(h.Sum(nil))
}

// Widgets returns the site's composed widgets and the current revision.
func (s *Store) Widgets() (map[string][]WidgetInstance, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readWidgets()
}

// SetWidgets atomically replaces the widget composition after validating its
// structure. Unknown widget types are rejected by the web layer before this.
func (s *Store) SetWidgets(revision string, areas map[string][]WidgetInstance) (string, error) {
	if err := validateWidgetAreas(areas); err != nil {
		return "", err
	}
	state := widgetsRecord{Version: schemaVersion, Nonce: rand.Text(), Areas: cloneWidgetAreas(areas)}
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > maxWidgetsFileSize {
		return "", ErrWidgetsTooLarge
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, currentRevision, err := s.readWidgets()
	_ = current
	if err != nil {
		return "", err
	}
	if currentRevision != revision {
		return "", ErrWidgetsConflict
	}
	if err := s.writeState(widgetsFile, state); err != nil {
		return "", err
	}
	return s.widgetsRevision(state), nil
}
