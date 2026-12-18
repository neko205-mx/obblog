package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrThemeSettingsConflict = errors.New("主题设置或声明已更改，请重新读取后再保存")
	ErrThemeSettingsTooLarge = errors.New("主题设置超过 512 KiB")
)

// Settings belong to a publication site, not the shared theme package. Keep one
// file per theme so an unavailable theme can't prevent the rest of the site opening.
type themeSettingsRecord struct {
	Version int            `json:"version"`
	Nonce   string         `json:"nonce"`
	Values  map[string]any `json:"values"`
}

func (s *Store) ThemeSettings(id string) (map[string]any, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.readThemeSettings(id)
}

func (s *Store) readThemeSettings(id string) (map[string]any, string, error) {
	if !templateThemeID.MatchString(id) {
		return nil, "", errors.New("无效的主题标识")
	}
	var state themeSettingsRecord
	found, err := s.readState("theme-"+id+".json", &state, &state.Version)
	if err != nil {
		return nil, "", err
	}
	if found && (state.Nonce == "" || state.Values == nil) {
		return nil, "", fmt.Errorf("%w：主题 %s 缺少设置或修订号", ErrInvalidStore, id)
	}
	return state.Values, s.themeSettingsRevision(id, state), nil
}

// Bind even a first edit to the selected vault and theme. A new nonce prevents
// a stale draft becoming current again after restoring the original values.
func (s *Store) themeSettingsRevision(id string, state themeSettingsRecord) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", s.dir, id)
	_ = json.NewEncoder(h).Encode(state)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Store) SetThemeSettings(id, revision string, values map[string]any) (string, error) {
	if values == nil {
		return "", errors.New("缺少主题设置")
	}
	state := themeSettingsRecord{Version: schemaVersion, Nonce: rand.Text(), Values: values}
	raw, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	if len(raw) > 512<<10 {
		return "", ErrThemeSettingsTooLarge
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, current, err := s.readThemeSettings(id)
	if err != nil {
		return "", err
	}
	if current != revision {
		return "", ErrThemeSettingsConflict
	}
	if err := s.writeState("theme-"+id+".json", state); err != nil {
		return "", err
	}
	return s.themeSettingsRevision(id, state), nil
}
