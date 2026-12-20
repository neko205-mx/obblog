package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"obblog/internal/pluginrpc"
	"obblog/internal/publication"
)

// Resource limits for one plugin process. Calls are serialized per process by
// pluginrpc; these limits bound what one misbehaving plugin can consume.
const (
	pluginMaxRequestBytes  = 256 << 10
	pluginMaxResponseBytes = 512 << 10
	pluginMemoryBytes      = 2 << 30
	pluginCPUSeconds       = 30
	pluginFileBytes        = 16 << 20
	pluginOpenFiles        = 128
	maxPluginWidgetCalls   = 8
	maxPluginJSONOutput    = 64 << 10
	maxPluginCardsOutput   = 128 << 10
	maxPluginEventQueue    = 64
)

type pluginClientHandle struct {
	fingerprint string
	client      *pluginrpc.Client
}

// pluginFingerprint binds a running process to the installed manifest and
// executable file. Updating either file replaces the process on next use.
func (a *App) pluginFingerprint(entry pluginEntry) (string, error) {
	execPath := filepath.Join(a.pluginDirectory(), entry.ID, filepath.FromSlash(entry.Manifest.Exec))
	info, err := os.Stat(execPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return "", errors.New("插件可执行文件不可用")
	}
	h := sha256.New()
	h.Write(entry.Raw)
	h.Write([]byte("\x00"))
	h.Write([]byte(entry.Manifest.Exec))
	fmt.Fprintf(h, "\x00%d\x00%d", info.Size(), info.ModTime().UnixNano())
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) pluginClient(entry pluginEntry) (*pluginrpc.Client, error) {
	if a.publications == nil {
		return nil, errors.New("发布数据不可用")
	}
	workDir, err := a.publications.PluginWorkDir(entry.ID)
	if err != nil {
		return nil, errors.New("无法准备插件工作目录，请检查磁盘空间与目录权限")
	}
	fingerprint, err := a.pluginFingerprint(entry)
	if err != nil {
		return nil, err
	}
	execPath := filepath.Join(a.pluginDirectory(), entry.ID, filepath.FromSlash(entry.Manifest.Exec))
	a.pluginMu.Lock()
	existing := a.pluginClients[entry.ID]
	if existing != nil && existing.fingerprint == fingerprint {
		client := existing.client
		a.pluginMu.Unlock()
		return client, nil
	}
	client := pluginrpc.NewClient(pluginrpc.Config{
		Path:    execPath,
		Dir:     workDir,
		Env:     []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + workDir, "TMPDIR=" + workDir, "LANG=C.UTF-8", "LC_ALL=C.UTF-8"},
		Timeout: time.Duration(entry.Manifest.timeout()) * time.Millisecond,
		Limits: pluginrpc.Limits{
			MemoryBytes: pluginMemoryBytes, CPUSeconds: pluginCPUSeconds, FileBytes: pluginFileBytes, OpenFiles: pluginOpenFiles,
			MaxRequest: pluginMaxRequestBytes, MaxResponse: pluginMaxResponseBytes,
		},
		Host: a.pluginStorageHost(entry.ID),
	})
	if a.pluginClients == nil {
		a.pluginClients = map[string]*pluginClientHandle{}
	}
	a.pluginClients[entry.ID] = &pluginClientHandle{fingerprint: fingerprint, client: client}
	a.pluginMu.Unlock()
	if existing != nil {
		existing.client.Close()
	}
	return client, nil
}

func (a *App) resetPluginClient(id string) {
	a.pluginMu.Lock()
	old := a.pluginClients[id]
	delete(a.pluginClients, id)
	a.pluginMu.Unlock()
	if old != nil {
		old.client.Close()
	}
}

func (a *App) closePluginClients() {
	a.pluginMu.Lock()
	old := a.pluginClients
	a.pluginClients = map[string]*pluginClientHandle{}
	a.pluginMu.Unlock()
	for _, handle := range old {
		handle.client.Close()
	}
}

func (a *App) notePluginError(id, message string) {
	a.pluginMu.Lock()
	defer a.pluginMu.Unlock()
	if a.pluginErrors == nil {
		a.pluginErrors = map[string]string{}
	}
	if message == "" {
		delete(a.pluginErrors, id)
		return
	}
	if len(message) > 300 {
		message = message[:300]
	}
	a.pluginErrors[id] = message
}

func (a *App) pluginRuntimeStatus(id string) (running bool, lastError string) {
	a.pluginMu.Lock()
	handle := a.pluginClients[id]
	stored := a.pluginErrors[id]
	a.pluginMu.Unlock()
	if handle != nil {
		running = handle.client.Running()
		if message := handle.client.LastError(); message != "" {
			lastError = message
		}
	}
	if lastError == "" {
		lastError = stored
	}
	return running, lastError
}

// callPlugin resolves the site's stored configuration and secrets, invokes one
// declared capability, and records a bounded diagnostic message on failure.
// Callers treat the returned bytes as untrusted data and validate them by kind.
func (a *App) callPlugin(ctx context.Context, entry pluginEntry, capability pluginCapability, input map[string]any) (json.RawMessage, error) {
	if entry.Error != "" {
		return nil, errors.New(entry.Error)
	}
	if a.publications == nil {
		return nil, errors.New("发布数据不可用")
	}
	record, _, err := a.publications.PluginRecord(entry.ID)
	if err != nil {
		a.notePluginError(entry.ID, "无法读取插件配置")
		return nil, errors.New("无法读取插件配置")
	}
	if !record.Authorized || !record.Enabled {
		return nil, errors.New("插件未授权或已停用")
	}
	var warnings []string
	config, _, err := resolveThemeFields(nil, entry.ID, []themeSettingsField(entry.Manifest.Config), record.Config, &warnings)
	if err != nil {
		a.notePluginError(entry.ID, "插件配置无效")
		return nil, errors.New("插件配置无效")
	}
	secrets := map[string]string{}
	for _, def := range entry.Manifest.Secrets {
		if value, ok := record.Secrets[def.ID]; ok && value != "" {
			secrets[def.ID] = value
		}
	}
	if input == nil {
		input = map[string]any{}
	}
	params := map[string]any{
		"capability": capability.ID,
		"version":    capability.Version,
		"input":      input,
		"config":     config,
		"secrets":    secrets,
	}
	client, err := a.pluginClient(entry)
	if err != nil {
		a.notePluginError(entry.ID, "无法启动插件进程")
		return nil, err
	}
	result, err := client.Invoke(ctx, params)
	if err != nil {
		a.notePluginError(entry.ID, err.Error())
		return nil, err
	}
	a.notePluginError(entry.ID, "")
	return result, nil
}

func decodePluginParams(params json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(params)) == 0 {
		return errors.New("缺少参数")
	}
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("参数后存在多余内容")
	}
	return nil
}

// pluginStorageHost is the controlled storage API a plugin may call back into.
// Data is scoped by the site's publication store and plugin ID; keys and value
// sizes are bounded and every failure is reported explicitly to the plugin.
func (a *App) pluginStorageHost(id string) pluginrpc.HostHandler {
	return func(method string, params json.RawMessage) (any, *pluginrpc.RPCError) {
		if a.publications == nil {
			return nil, &pluginrpc.RPCError{Code: "storage_unavailable", Message: "发布数据不可用"}
		}
		switch method {
		case "storage.get":
			var input struct {
				Key string `json:"key"`
			}
			if decodePluginParams(params, &input) != nil {
				return nil, &pluginrpc.RPCError{Code: "invalid_params", Message: "无效的存储读取请求"}
			}
			value, found, err := a.publications.PluginDataGet(id, input.Key)
			if err != nil {
				return nil, a.pluginStorageRPCError(id, err)
			}
			if !found {
				return map[string]any{"found": false}, nil
			}
			return map[string]any{"found": true, "value": value}, nil
		case "storage.set":
			var input struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			}
			if decodePluginParams(params, &input) != nil || len(bytes.TrimSpace(input.Value)) == 0 {
				return nil, &pluginrpc.RPCError{Code: "invalid_params", Message: "无效的存储写入请求"}
			}
			var value any
			if json.Unmarshal(input.Value, &value) != nil {
				return nil, &pluginrpc.RPCError{Code: "invalid_params", Message: "无效的存储值"}
			}
			if err := a.publications.PluginDataSet(id, input.Key, value); err != nil {
				return nil, a.pluginStorageRPCError(id, err)
			}
			return map[string]any{}, nil
		case "storage.delete":
			var input struct {
				Key string `json:"key"`
			}
			if decodePluginParams(params, &input) != nil {
				return nil, &pluginrpc.RPCError{Code: "invalid_params", Message: "无效的存储删除请求"}
			}
			if err := a.publications.PluginDataDelete(id, input.Key); err != nil {
				return nil, a.pluginStorageRPCError(id, err)
			}
			return map[string]any{}, nil
		default:
			return nil, &pluginrpc.RPCError{Code: "method_not_found", Message: "不支持的插件请求"}
		}
	}
}

func (a *App) pluginStorageRPCError(id string, err error) *pluginrpc.RPCError {
	switch {
	case errors.Is(err, publication.ErrPluginStorageFull):
		return &pluginrpc.RPCError{Code: "storage_full", Message: "插件数据超过 256 KiB"}
	case errors.Is(err, publication.ErrPluginStorageInvalid):
		return &pluginrpc.RPCError{Code: "storage_invalid", Message: "无效的插件数据键或值"}
	case errors.Is(err, publication.ErrInvalidStore):
		a.notePluginError(id, "插件数据文件格式无效，请修复后重试")
		return &pluginrpc.RPCError{Code: "storage_invalid", Message: "插件数据格式无效，请修复后重试"}
	default:
		log.Printf("plugin %s storage: %v", id, err)
		a.notePluginError(id, "插件数据写入失败，请检查磁盘空间与目录权限")
		return &pluginrpc.RPCError{Code: "storage_failed", Message: "插件数据读取或写入失败"}
	}
}

// checkThemePluginDependencies verifies theme-declared plugin requirements
// using manifests and saved site authorization only. It never launches a
// plugin, including while activating or previewing a theme.
func (a *App) checkThemePluginDependencies(t publicTheme) error {
	if len(t.pluginDependencies) == 0 {
		return nil
	}
	entries, err := a.pluginCatalog()
	if err != nil {
		return fmt.Errorf("无法读取插件目录：%v", err)
	}
	var records map[string]publication.PluginRecord
	stateErr := errors.New("发布数据不可用")
	if a.publications != nil {
		records, stateErr = a.publications.PluginRecords()
	}
	var missing []string
	for _, dep := range t.pluginDependencies {
		required := dep.Required != nil && *dep.Required
		if !required {
			continue
		}
		reason := ""
		var entry *pluginEntry
		for i := range entries {
			if entries[i].ID == dep.ID {
				entry = &entries[i]
				break
			}
		}
		switch {
		case entry == nil:
			reason = "插件未安装"
		case entry.Error != "":
			reason = "插件清单无效"
		default:
			capability, ok := entry.Manifest.capability(dep.Capability)
			if !ok {
				reason = "缺少声明的能力"
			} else if capability.Version < dep.Version {
				reason = fmt.Sprintf("能力版本过低，需要 %d，当前 %d", dep.Version, capability.Version)
			} else if stateErr != nil {
				reason = "无法读取插件配置"
			} else if record, ok := records[dep.ID]; !ok || !record.Authorized {
				reason = "插件未授权"
			} else if !record.Enabled {
				reason = "插件已停用"
			}
		}
		if reason != "" {
			missing = append(missing, fmt.Sprintf("%s/%s（版本 %d）：%s", dep.ID, dep.Capability, dep.Version, reason))
		}
	}
	if len(missing) > 0 {
		return errors.New("缺少必需插件依赖：" + strings.Join(missing, "；"))
	}
	return nil
}
