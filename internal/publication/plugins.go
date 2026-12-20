package publication

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"unicode/utf8"
)

const (
	pluginsFile          = "plugins.json"
	MaxPluginConfigBytes = 64 << 10
	MaxPluginSecrets     = 16
	MaxPluginSecretLen   = 4096
	MaxPluginDataBytes   = 256 << 10
	maxPluginValueBytes  = 64 << 10
)

var (
	ErrPluginConflict       = errors.New("插件设置已更改，请重新读取后再保存")
	ErrInvalidPluginState   = errors.New("无效的插件设置")
	ErrPluginStorageInvalid = errors.New("无效的插件数据")
	ErrPluginStorageFull    = errors.New("插件数据超过 256 KiB")
	pluginIDPattern         = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	pluginDataKeyPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	pluginSecretKeyPattern  = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)
)

func ValidPluginID(id string) bool { return pluginIDPattern.MatchString(id) }

// PluginRecord is the site's persisted state for one plugin. Config values and
// secrets are optional for a plugin that declares none; Nonce makes each write
// a distinct revision. Secrets are never serialized to admin or public views.
type PluginRecord struct {
	Authorized bool              `json:"authorized"`
	Enabled    bool              `json:"enabled"`
	Config     map[string]any    `json:"config"`
	Secrets    map[string]string `json:"secrets"`
	Nonce      string            `json:"nonce"`
}

type pluginsRecord struct {
	Version int                      `json:"version"`
	Plugins map[string]*PluginRecord `json:"plugins"`
}

type pluginDataRecord struct {
	Version int            `json:"version"`
	Values  map[string]any `json:"values"`
}

func emptyPluginRecord() PluginRecord {
	return PluginRecord{Config: map[string]any{}, Secrets: map[string]string{}}
}

func cloneJSONValue(value any) any {
	switch current := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(current))
		for key, item := range current {
			out[key] = cloneJSONValue(item)
		}
		return out
	case []any:
		out := make([]any, len(current))
		for i, item := range current {
			out[i] = cloneJSONValue(item)
		}
		return out
	case string, float64, bool, nil:
		return current
	default:
		return current
	}
}

func clonePluginRecord(record *PluginRecord) PluginRecord {
	if record == nil {
		return emptyPluginRecord()
	}
	out := PluginRecord{Authorized: record.Authorized, Enabled: record.Enabled, Nonce: record.Nonce}
	out.Config = make(map[string]any, len(record.Config))
	for key, value := range record.Config {
		out.Config[key] = cloneJSONValue(value)
	}
	out.Secrets = make(map[string]string, len(record.Secrets))
	for key, value := range record.Secrets {
		out.Secrets[key] = value
	}
	return out
}

func validatePluginRecordContent(record PluginRecord) error {
	if record.Config == nil || record.Secrets == nil || record.Enabled && !record.Authorized {
		return ErrInvalidPluginState
	}
	rawConfig, err := json.Marshal(record.Config)
	if err != nil || len(rawConfig) > MaxPluginConfigBytes {
		return ErrInvalidPluginState
	}
	if len(record.Secrets) > MaxPluginSecrets {
		return ErrInvalidPluginState
	}
	total := 0
	for key, value := range record.Secrets {
		if !pluginSecretKeyPattern.MatchString(key) || len(value) > MaxPluginSecretLen || !utf8.ValidString(value) {
			return ErrInvalidPluginState
		}
		total += len(key) + len(value)
	}
	if total > MaxPluginConfigBytes {
		return ErrInvalidPluginState
	}
	return nil
}

func (s *Store) readPlugins() (map[string]*PluginRecord, error) {
	var state pluginsRecord
	found, err := s.readState(pluginsFile, &state, &state.Version)
	if err != nil {
		return nil, err
	}
	if !found {
		return map[string]*PluginRecord{}, nil
	}
	if state.Plugins == nil {
		return nil, fmt.Errorf("%w：%s 缺少插件集合", ErrInvalidStore, pluginsFile)
	}
	for id, record := range state.Plugins {
		if !ValidPluginID(id) || record == nil || record.Nonce == "" || validatePluginRecordContent(*record) != nil {
			return nil, fmt.Errorf("%w：%s 中的插件 %q 记录无效", ErrInvalidStore, pluginsFile, id)
		}
	}
	return state.Plugins, nil
}

func (s *Store) pluginRecordRevision(id string, record *PluginRecord) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00plugin\x00%s\x00", s.dir, id)
	if record == nil {
		h.Write([]byte("absent"))
	} else {
		_ = json.NewEncoder(h).Encode(record)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// PluginRecords returns every site-owned plugin record. Records for plugins
// whose directories were removed stay stored until the administrator changes
// them or removes the data directory.
func (s *Store) PluginRecords() (map[string]PluginRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stored, err := s.readPlugins()
	if err != nil {
		return nil, err
	}
	out := make(map[string]PluginRecord, len(stored))
	for id, record := range stored {
		out[id] = clonePluginRecord(record)
	}
	return out, nil
}

// PluginRecord returns one plugin's site state, or an empty record when it has
// never been configured, together with the revision expected by the next write.
func (s *Store) PluginRecord(id string) (PluginRecord, string, error) {
	if !ValidPluginID(id) {
		return PluginRecord{}, "", ErrInvalidPluginState
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	stored, err := s.readPlugins()
	if err != nil {
		return PluginRecord{}, "", err
	}
	record := stored[id]
	if record == nil {
		return emptyPluginRecord(), s.pluginRecordRevision(id, nil), nil
	}
	return clonePluginRecord(record), s.pluginRecordRevision(id, record), nil
}

// SetPluginRecord atomically replaces one site-owned plugin record after
// checking its revision. A damaged store is never overwritten.
func (s *Store) SetPluginRecord(id, revision string, record PluginRecord) (string, error) {
	if !ValidPluginID(id) || validatePluginRecordContent(record) != nil {
		return "", ErrInvalidPluginState
	}
	next := clonePluginRecord(&record)
	next.Nonce = rand.Text()
	raw, err := json.Marshal(pluginsRecord{Version: schemaVersion, Plugins: map[string]*PluginRecord{id: &next}})
	if err != nil {
		return "", err
	}
	if len(raw) > 256<<10 {
		return "", ErrInvalidPluginState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.readPlugins()
	if err != nil {
		return "", err
	}
	expected := s.pluginRecordRevision(id, current[id])
	if revision != expected {
		return "", ErrPluginConflict
	}
	current[id] = &next
	if err := s.writeState(pluginsFile, pluginsRecord{Version: schemaVersion, Plugins: current}); err != nil {
		return "", err
	}
	return s.pluginRecordRevision(id, &next), nil
}

func (s *Store) pluginDataPath(id string) string {
	return filepath.Join("plugins", id, "data.json")
}

// PluginWorkDir creates and returns the isolated working directory for one
// site's plugin. It is the child process's cwd and temporary directory; host
// mediated data lives beside it in data.json.
func (s *Store) PluginWorkDir(id string) (string, error) {
	if !ValidPluginID(id) {
		return "", ErrInvalidPluginState
	}
	dir := filepath.Join(s.dir, "plugins", id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func (s *Store) readPluginData(id string) (map[string]any, error) {
	var state pluginDataRecord
	found, err := s.readState(s.pluginDataPath(id), &state, &state.Version)
	if err != nil {
		return nil, err
	}
	if !found {
		return map[string]any{}, nil
	}
	if state.Values == nil {
		return nil, fmt.Errorf("%w：插件 %s 缺少数据记录", ErrInvalidStore, id)
	}
	total := 0
	for key, value := range state.Values {
		raw, err := json.Marshal(value)
		if !pluginDataKeyPattern.MatchString(key) || err != nil || len(raw) > maxPluginValueBytes {
			return nil, fmt.Errorf("%w：插件 %s 的数据记录无效", ErrInvalidStore, id)
		}
		total += len(key) + len(raw)
	}
	if total > MaxPluginDataBytes {
		return nil, fmt.Errorf("%w：插件 %s 的数据超过 256 KiB", ErrInvalidStore, id)
	}
	return state.Values, nil
}

// PluginDataGet reads one value from the plugin's site-scoped data store.
func (s *Store) PluginDataGet(id, key string) (any, bool, error) {
	if !ValidPluginID(id) || !pluginDataKeyPattern.MatchString(key) {
		return nil, false, ErrPluginStorageInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	values, err := s.readPluginData(id)
	if err != nil {
		return nil, false, err
	}
	value, ok := values[key]
	if !ok {
		return nil, false, nil
	}
	return cloneJSONValue(value), true, nil
}

// PluginDataSet atomically stores one bounded JSON value for a plugin. Data is
// kept per publication site and plugin ID, separate from config and secrets.
func (s *Store) PluginDataSet(id, key string, value any) error {
	if !ValidPluginID(id) || !pluginDataKeyPattern.MatchString(key) {
		return ErrPluginStorageInvalid
	}
	rawValue, err := json.Marshal(value)
	if err != nil || len(rawValue) > maxPluginValueBytes || bytes.Equal(bytes.TrimSpace(rawValue), []byte("null")) {
		return ErrPluginStorageInvalid
	}
	var normalized any
	if err := json.Unmarshal(rawValue, &normalized); err != nil {
		return ErrPluginStorageInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	values, err := s.readPluginData(id)
	if err != nil {
		return err
	}
	values[key] = normalized
	payload, err := json.Marshal(values)
	if err != nil {
		return ErrPluginStorageInvalid
	}
	if len(payload) > MaxPluginDataBytes {
		return ErrPluginStorageFull
	}
	return s.writeState(s.pluginDataPath(id), pluginDataRecord{Version: schemaVersion, Values: values})
}

// PluginDataDelete removes one key from the plugin data store.
func (s *Store) PluginDataDelete(id, key string) error {
	if !ValidPluginID(id) || !pluginDataKeyPattern.MatchString(key) {
		return ErrPluginStorageInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	values, err := s.readPluginData(id)
	if err != nil {
		return err
	}
	if _, ok := values[key]; !ok {
		return nil
	}
	delete(values, key)
	return s.writeState(s.pluginDataPath(id), pluginDataRecord{Version: schemaVersion, Values: values})
}
