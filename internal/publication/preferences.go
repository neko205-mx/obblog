package publication

import (
	"errors"
	"maps"
	"slices"
)

// Preference describes one toggle in the order shown in settings.
type Preference struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Section string `json:"section"`
	Default bool   `json:"default"`
	Value   bool   `json:"value"`
}

var prefs = []Preference{
	{Key: "editor.autoPreview", Label: "编辑时实时预览", Section: "编辑", Default: true},
	{Key: "editor.spellcheck", Label: "拼写检查", Section: "编辑"},
	{Key: "editor.confirmDiscard", Label: "退出前提示未保存草稿", Section: "编辑", Default: true},
	{Key: "graph.hoverPreview", Label: "图谱悬停显示标题和路径", Section: "阅读", Default: true},
}

func knownPreference(key string) bool {
	return slices.ContainsFunc(prefs, func(p Preference) bool { return key == p.Key })
}

func preferences(values map[string]bool) []Preference {
	result := slices.Clone(prefs)
	for i, p := range result {
		value, ok := values[p.Key]
		if !ok {
			value = p.Default
		}
		result[i].Value = value
	}
	return result
}

func (s *Store) Preferences() []Preference {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return preferences(s.values)
}

// SetPreferences merges only known keys. Failed writes leave the prior values intact.
func (s *Store) SetPreferences(values map[string]bool) ([]Preference, error) {
	for key := range values {
		if !knownPreference(key) {
			return nil, errors.New("未知的设置项：" + key)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.values)
	maps.Copy(next, values)
	if err := s.writeState(prefsFile, map[string]any{"version": schemaVersion, "values": next}); err != nil {
		return nil, err
	}
	s.values = next
	return preferences(next), nil
}
