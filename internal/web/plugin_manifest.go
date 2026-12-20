package web

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"obblog/internal/events"
)

const (
	maxPluginManifestSize = 256 << 10
	maxPlugins            = 32
	maxPluginFields       = 128
	maxPluginCapabilities = 32
	maxPluginSecrets      = 16
	maxPluginEvents       = 16
	maxPluginAPI          = 16
	maxPluginDeps         = 16
	pluginAPIVersion      = 1
	defaultPluginTimeout  = 2000
	minPluginTimeout      = 100
	maxPluginTimeout      = 5000

	pluginKindCards = "cards.list"
	pluginKindJSON  = "json.read"
	pluginKindEvent = "event.handler"
)

var (
	pluginIDPattern          = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	pluginCapabilityPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}(?:\.[a-z][a-z0-9-]{0,31})?$`)
	pluginExecPath           = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_./-]{0,127}$`)
	pluginSecretPattern      = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)
	pluginKindVersions       = map[string]int{pluginKindCards: 1, pluginKindJSON: 1, pluginKindEvent: 1}
	knownPluginEventTypes    = map[string]bool{events.ThemeActivated: true, events.ThemeDeactivated: true, events.ThemeSettingsUpdated: true, events.PostPublished: true, events.PostUpdated: true, events.PostUnpublished: true, events.PagePublished: true, events.PageUpdated: true, events.PageRemoved: true}
	pluginPublicCapableKinds = map[string]bool{pluginKindCards: true, pluginKindJSON: true}
)

type pluginSecretDef struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type pluginCapability struct {
	ID          string        `json:"id"`
	Kind        string        `json:"kind"`
	Version     int           `json:"version"`
	Label       string        `json:"label"`
	Description string        `json:"description,omitempty"`
	Input       contentFields `json:"input,omitempty"`
}

type pluginEventSubscription struct {
	Type       string `json:"type"`
	Capability string `json:"capability"`
}

type pluginAPIEndpoint struct {
	ID          string `json:"id"`
	Capability  string `json:"capability"`
	Description string `json:"description,omitempty"`
}

type pluginManifest struct {
	Name         string                    `json:"name"`
	Version      string                    `json:"version"`
	APIVersion   int                       `json:"apiVersion"`
	Description  string                    `json:"description,omitempty"`
	Exec         string                    `json:"exec"`
	TimeoutMs    int                       `json:"timeoutMs,omitempty"`
	Config       contentFields             `json:"config,omitempty"`
	Secrets      []pluginSecretDef         `json:"secrets,omitempty"`
	Capabilities []pluginCapability        `json:"capabilities"`
	Events       []pluginEventSubscription `json:"events,omitempty"`
	API          []pluginAPIEndpoint       `json:"api,omitempty"`
}

type themePluginDependency struct {
	ID         string `json:"id"`
	Capability string `json:"capability"`
	Version    int    `json:"version"`
	Required   *bool  `json:"required"`
}

// pluginEntry is one directory found under <data>/plugins. Invalid manifests
// remain visible to the administrator with an explicit error, but are never
// launched or treated as available capabilities.
type pluginEntry struct {
	ID       string
	Manifest pluginManifest
	Raw      []byte
	Error    string
}

func validatePluginExecPath(name string) bool {
	if !validAssetPath(name) || !pluginExecPath.MatchString(name) || strings.HasSuffix(name, "/") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

func (m pluginManifest) timeout() int {
	if m.TimeoutMs == 0 {
		return defaultPluginTimeout
	}
	return m.TimeoutMs
}

func (m pluginManifest) capability(id string) (pluginCapability, bool) {
	for _, capability := range m.Capabilities {
		if capability.ID == id {
			return capability, true
		}
	}
	return pluginCapability{}, false
}

func (m pluginManifest) eventCapability(eventType string) (pluginCapability, bool) {
	for _, subscription := range m.Events {
		if subscription.Type == eventType {
			return m.capability(subscription.Capability)
		}
	}
	return pluginCapability{}, false
}

func (m pluginManifest) apiEndpoint(id string) (pluginAPIEndpoint, pluginCapability, bool) {
	for _, endpoint := range m.API {
		if endpoint.ID == id {
			capability, ok := m.capability(endpoint.Capability)
			return endpoint, capability, ok
		}
	}
	return pluginAPIEndpoint{}, pluginCapability{}, false
}

func validatePluginFields(fields contentFields, label string) error {
	if len(fields) > maxPluginFields {
		return fmt.Errorf("%s 最多声明 %d 个字段", label, maxPluginFields)
	}
	if err := fields.validate(false); err != nil {
		return fmt.Errorf("%s：%w", label, err)
	}
	return nil
}

func parsePluginManifest(id string, raw []byte) (pluginManifest, error) {
	var manifest pluginManifest
	if len(raw) > maxPluginManifestSize {
		return manifest, errors.New("plugin.json 不能超过 256 KiB")
	}
	if err := decodeThemeJSON(raw, &manifest); err != nil {
		return manifest, fmt.Errorf("plugin.json: %w", err)
	}
	if !pluginIDPattern.MatchString(id) {
		return manifest, errors.New("插件 ID 无效")
	}
	if strings.TrimSpace(manifest.Name) == "" || len(manifest.Name) > 160 || strings.TrimSpace(manifest.Version) == "" || len(manifest.Version) > 40 || len(manifest.Description) > 1000 {
		return manifest, errors.New("plugin.json 缺少有效的名称或版本")
	}
	if manifest.APIVersion != pluginAPIVersion {
		return manifest, fmt.Errorf("不支持的插件接口版本 %d，仅接受版本 %d", manifest.APIVersion, pluginAPIVersion)
	}
	if !validatePluginExecPath(manifest.Exec) {
		return manifest, errors.New("插件可执行文件路径无效")
	}
	if manifest.TimeoutMs != 0 && (manifest.TimeoutMs < minPluginTimeout || manifest.TimeoutMs > maxPluginTimeout) {
		return manifest, fmt.Errorf("timeoutMs 必须在 %d–%d 之间", minPluginTimeout, maxPluginTimeout)
	}
	if err := validatePluginFields(manifest.Config, "插件配置"); err != nil {
		return manifest, err
	}
	if len(manifest.Secrets) > maxPluginSecrets {
		return manifest, fmt.Errorf("最多声明 %d 个密钥", maxPluginSecrets)
	}
	secretIDs := map[string]bool{}
	for _, secret := range manifest.Secrets {
		if !pluginSecretPattern.MatchString(secret.ID) || secretIDs[secret.ID] || !validThemeLabel(secret.Label) || len(secret.Description) > 500 {
			return manifest, fmt.Errorf("无效或重复的插件密钥 %q", secret.ID)
		}
		secretIDs[secret.ID] = true
	}
	if len(manifest.Capabilities) == 0 || len(manifest.Capabilities) > maxPluginCapabilities {
		return manifest, errors.New("插件需声明 1–32 个能力")
	}
	capabilities := map[string]pluginCapability{}
	for _, capability := range manifest.Capabilities {
		if !pluginCapabilityPattern.MatchString(capability.ID) {
			return manifest, fmt.Errorf("无效的插件能力标识 %q", capability.ID)
		}
		if _, exists := capabilities[capability.ID]; exists {
			return manifest, fmt.Errorf("重复的插件能力 %q", capability.ID)
		}
		supported, ok := pluginKindVersions[capability.Kind]
		if !ok {
			return manifest, fmt.Errorf("能力 %q 使用了不支持的插件能力类型 %q", capability.ID, capability.Kind)
		}
		if capability.Version != supported {
			return manifest, fmt.Errorf("能力 %q 不支持版本 %d，仅支持版本 %d", capability.ID, capability.Version, supported)
		}
		if !validThemeLabel(capability.Label) || len(capability.Description) > 500 {
			return manifest, fmt.Errorf("能力 %q 缺少有效的名称或描述过长", capability.ID)
		}
		if capability.Kind == pluginKindEvent && len(capability.Input) > 0 {
			return manifest, fmt.Errorf("事件处理能力 %q 不接受输入字段", capability.ID)
		}
		if err := validatePluginFields(capability.Input, fmt.Sprintf("能力 %q 的输入", capability.ID)); err != nil {
			return manifest, err
		}
		capabilities[capability.ID] = capability
	}
	if len(manifest.Events) > maxPluginEvents {
		return manifest, fmt.Errorf("最多声明 %d 个事件订阅", maxPluginEvents)
	}
	eventTypes := map[string]bool{}
	for _, subscription := range manifest.Events {
		if !knownPluginEventTypes[subscription.Type] || eventTypes[subscription.Type] {
			return manifest, fmt.Errorf("无效或重复的事件订阅 %q", subscription.Type)
		}
		capability, ok := capabilities[subscription.Capability]
		if !ok || capability.Kind != pluginKindEvent {
			return manifest, fmt.Errorf("事件 %q 必须绑定事件处理能力", subscription.Type)
		}
		eventTypes[subscription.Type] = true
	}
	if len(manifest.API) > maxPluginAPI {
		return manifest, fmt.Errorf("最多声明 %d 个公开接口", maxPluginAPI)
	}
	endpointIDs := map[string]bool{}
	apiCapabilities := map[string]bool{}
	for _, endpoint := range manifest.API {
		if !pluginIDPattern.MatchString(endpoint.ID) || endpointIDs[endpoint.ID] || len(endpoint.Description) > 500 {
			return manifest, fmt.Errorf("无效或重复的插件接口 %q", endpoint.ID)
		}
		capability, ok := capabilities[endpoint.Capability]
		if !ok || !pluginPublicCapableKinds[capability.Kind] || apiCapabilities[capability.ID] {
			return manifest, fmt.Errorf("插件接口 %q 必须绑定一个只读数据能力", endpoint.ID)
		}
		endpointIDs[endpoint.ID] = true
		apiCapabilities[capability.ID] = true
	}
	return manifest, nil
}

func validateThemePluginDependencies(deps []themePluginDependency) error {
	if len(deps) > maxPluginDeps {
		return fmt.Errorf("最多声明 %d 个插件依赖", maxPluginDeps)
	}
	seen := map[string]bool{}
	for _, dep := range deps {
		key := dep.ID + "\x00" + dep.Capability
		if !pluginIDPattern.MatchString(dep.ID) || !pluginCapabilityPattern.MatchString(dep.Capability) || dep.Version < 1 || dep.Required == nil || seen[key] {
			return fmt.Errorf("无效或重复的插件依赖 %q", dep.ID)
		}
		seen[key] = true
	}
	return nil
}

func (a *App) pluginDirectory() string { return filepath.Join(a.dataDir, "plugins") }

func openPluginRoot(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return root, nil
}

// pluginCatalog reads manifests and checks executable files only. It never
// starts a plugin process, so scanning, previews and validation stay inert.
func (a *App) pluginCatalog() ([]pluginEntry, error) {
	entries, err := os.ReadDir(a.pluginDirectory())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && pluginIDPattern.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	if len(names) > maxPlugins {
		return nil, fmt.Errorf("插件目录数量超过上限 %d", maxPlugins)
	}
	slices.Sort(names)
	var result []pluginEntry
	for _, id := range names {
		item := pluginEntry{ID: id}
		root, err := openPluginRoot(a.pluginDirectory())
		if err != nil {
			return nil, err
		}
		pluginRoot, err := openThemeDir(root, id)
		root.Close()
		if err != nil {
			item.Error = "插件目录不存在或无法读取"
			result = append(result, item)
			continue
		}
		raw, err := readThemeFile(pluginRoot, "plugin.json", maxPluginManifestSize)
		if err != nil {
			pluginRoot.Close()
			item.Error = "无法读取 plugin.json"
			result = append(result, item)
			continue
		}
		manifest, err := parsePluginManifest(id, raw)
		if err != nil {
			pluginRoot.Close()
			item.Error = err.Error()
			result = append(result, item)
			continue
		}
		execFile, err := openThemeFile(pluginRoot, manifest.Exec)
		if err != nil {
			pluginRoot.Close()
			item.Error = "插件可执行文件不存在或不是普通文件"
			result = append(result, item)
			continue
		}
		info, statErr := execFile.Stat()
		execFile.Close()
		pluginRoot.Close()
		if statErr != nil || info.Mode()&0111 == 0 {
			item.Error = "插件可执行文件没有执行权限"
			result = append(result, item)
			continue
		}
		item.Manifest, item.Raw = manifest, raw
		result = append(result, item)
	}
	return result, nil
}

func (a *App) pluginEntryByID(id string) (pluginEntry, bool, error) {
	catalog, err := a.pluginCatalog()
	if err != nil {
		return pluginEntry{}, false, err
	}
	for _, entry := range catalog {
		if entry.ID == id {
			return entry, true, nil
		}
	}
	return pluginEntry{}, false, nil
}
