package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWebPluginHelper is the protocol endpoint for the test plugin. Normal
// test runs skip it; a generated shell script execs the test binary with
// OB_WEB_PLUGIN_HELPER=1, so plugin tests need no separately built binary.
func TestWebPluginHelper(t *testing.T) {
	if os.Getenv("OB_WEB_PLUGIN_HELPER") != "1" {
		return
	}
	if err := runWebPluginHelper(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type helperRPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type helperConn struct {
	reader  *bufio.Reader
	writer  *bufio.Writer
	next    int64
	secrets map[string]string
}

func (c *helperConn) callHost(method string, params any) (json.RawMessage, *helperRPCError) {
	c.next++
	id := fmt.Sprintf("p%d", c.next)
	line, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, &helperRPCError{Code: "encode", Message: "encode failed"}
	}
	if _, err := c.writer.Write(append(line, '\n')); err != nil {
		return nil, &helperRPCError{Code: "host_closed", Message: "host closed"}
	}
	if err := c.writer.Flush(); err != nil {
		return nil, &helperRPCError{Code: "host_closed", Message: "host closed"}
	}
	for {
		responseLine, err := c.reader.ReadBytes('\n')
		if err != nil {
			return nil, &helperRPCError{Code: "host_closed", Message: "host closed"}
		}
		var response struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  json.RawMessage `json:"result"`
			Error   *helperRPCError `json:"error"`
		}
		if json.Unmarshal(bytes.TrimSpace(responseLine), &response) != nil || response.JSONRPC != "2.0" {
			return nil, &helperRPCError{Code: "host_protocol", Message: "bad host response"}
		}
		if string(bytes.TrimSpace(response.ID)) != `"`+id+`"` {
			continue
		}
		if response.Error != nil {
			return nil, response.Error
		}
		return response.Result, nil
	}
}

func (c *helperConn) storageGet(key string) (any, bool, *helperRPCError) {
	raw, rpcErr := c.callHost("storage.get", map[string]string{"key": key})
	if rpcErr != nil {
		return nil, false, rpcErr
	}
	var response struct {
		Found bool            `json:"found"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, false, &helperRPCError{Code: "storage_invalid", Message: "bad storage response"}
	}
	if !response.Found {
		return nil, false, nil
	}
	var value any
	if err := json.Unmarshal(response.Value, &value); err != nil {
		return nil, false, &helperRPCError{Code: "storage_invalid", Message: "bad storage value"}
	}
	return value, true, nil
}

func (c *helperConn) storageSet(key string, value any) *helperRPCError {
	raw, err := json.Marshal(value)
	if err != nil {
		return &helperRPCError{Code: "storage_invalid", Message: "encode failed"}
	}
	_, rpcErr := c.callHost("storage.set", map[string]any{"key": key, "value": json.RawMessage(raw)})
	return rpcErr
}

type webHelperInvoke struct {
	Capability string            `json:"capability"`
	Input      json.RawMessage   `json:"input"`
	Config     json.RawMessage   `json:"config"`
	Secrets    map[string]string `json:"secrets"`
}

func (c *helperConn) handleInvoke(raw json.RawMessage) (any, *helperRPCError) {
	var params webHelperInvoke
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &helperRPCError{Code: "invalid_params", Message: "bad params"}
	}
	if file, err := os.OpenFile("invoked.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		_, _ = file.WriteString(params.Capability + "\n")
		_ = file.Close()
	}
	c.secrets = params.Secrets
	var config struct {
		Label     string `json:"label"`
		EventMode string `json:"eventMode"`
	}
	if len(bytes.TrimSpace(params.Config)) > 0 && json.Unmarshal(params.Config, &config) != nil {
		return nil, &helperRPCError{Code: "invalid_config", Message: "bad config"}
	}
	if config.Label == "" {
		config.Label = "default-label"
	}
	if config.EventMode == "" {
		config.EventMode = "ok"
	}
	var mode string
	var delayMs int
	var marker string
	var count int
	switch params.Capability {
	case "cards":
		var input struct {
			Mode    string `json:"mode"`
			DelayMs int    `json:"delayMs"`
			Count   int    `json:"count"`
			Marker  string `json:"marker"`
		}
		_ = json.Unmarshal(params.Input, &input)
		mode, delayMs, marker, count = input.Mode, input.DelayMs, input.Marker, input.Count
		if mode == "" {
			mode = "ok"
		}
		switch mode {
		case "ok":
			if count <= 0 {
				count = 2
			}
			items := make([]map[string]string, 0, count)
			for i := 0; i < count; i++ {
				items = append(items, map[string]string{
					"title": fmt.Sprintf("Card %d %s", i+1, marker),
					"url":   fmt.Sprintf("https://example.org/item/%d", i+1),
					"image": fmt.Sprintf("https://example.org/img/%d.png", i+1),
					"meta":  fmt.Sprintf("mode=ok;marker=%s;config=%s", marker, config.Label),
				})
			}
			return map[string]any{"items": items}, nil
		case "invalid":
			return map[string]any{"items": []map[string]string{{"title": "", "url": "javascript:alert(1)"}}}, nil
		default:
			return c.genericMode(mode, delayMs, marker)
		}
	case "json":
		var input struct {
			Mode    string `json:"mode"`
			DelayMs int    `json:"delayMs"`
			Marker  string `json:"marker"`
		}
		_ = json.Unmarshal(params.Input, &input)
		mode, delayMs, marker = input.Mode, input.DelayMs, input.Marker
		if mode == "" {
			mode = "ok"
		}
		switch mode {
		case "ok":
			return map[string]any{
				"mode": "ok", "marker": marker, "configValue": config.Label,
				"hasSecret": c.secrets["token"] != "", "secretLen": len(c.secrets["token"]),
			}, nil
		case "invalid":
			return []any{1, 2, 3}, nil
		case "counter":
			value, found, rpcErr := c.storageGet("counter")
			if rpcErr != nil {
				return nil, rpcErr
			}
			number := float64(0)
			if found {
				if existing, ok := value.(float64); ok {
					number = existing
				}
			}
			number++
			if rpcErr = c.storageSet("counter", number); rpcErr != nil {
				return nil, rpcErr
			}
			return map[string]any{"counter": number}, nil
		case "storage_error":
			if rpcErr := c.storageSet("big", strings.Repeat("x", 70000)); rpcErr != nil {
				return nil, rpcErr
			}
			return map[string]any{"stored": true}, nil
		default:
			return c.genericMode(mode, delayMs, marker)
		}
	case "stats":
		value, found, rpcErr := c.storageGet("events")
		if rpcErr != nil {
			return nil, rpcErr
		}
		if !found || value == nil {
			value = map[string]any{}
		}
		return map[string]any{"events": value}, nil
	case "record":
		if config.EventMode == "crash" {
			os.Exit(4)
		}
		var input struct {
			Event struct {
				Type string `json:"type"`
			} `json:"event"`
		}
		if json.Unmarshal(params.Input, &input) != nil || input.Event.Type == "" {
			return nil, &helperRPCError{Code: "invalid_input", Message: "missing event"}
		}
		if input.Event.Type == "page.updated" {
			return map[string]any{}, c.storageSet("last-page", params.Input)
		}
		value, found, rpcErr := c.storageGet("events")
		if rpcErr != nil {
			return nil, rpcErr
		}
		counts := map[string]any{}
		if found {
			if existing, ok := value.(map[string]any); ok {
				counts = existing
			}
		}
		previous, _ := counts[input.Event.Type].(float64)
		counts[input.Event.Type] = previous + 1
		if rpcErr = c.storageSet("events", counts); rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{}, nil
	default:
		return nil, &helperRPCError{Code: "unknown_capability", Message: "unknown capability"}
	}
}

func (c *helperConn) genericMode(mode string, delayMs int, marker string) (any, *helperRPCError) {
	switch mode {
	case "crash":
		os.Exit(8)
		return nil, &helperRPCError{Code: "crashed", Message: "unreachable"}
	case "sleep":
		time.Sleep(time.Duration(delayMs) * time.Millisecond)
		return map[string]any{"mode": "ok", "slept": delayMs}, nil
	case "malformed":
		_, _ = c.writer.WriteString("{bad json\n")
		_ = c.writer.Flush()
		return nil, c.waitForHostClose()
	case "oversize":
		big := `{"jsonrpc":"2.0","id":1,"result":{"data":"` + strings.Repeat("x", 600<<10) + `"}}` + "\n"
		_, _ = c.writer.WriteString(big)
		_ = c.writer.Flush()
		return nil, c.waitForHostClose()
	case "wrongid":
		_, _ = c.writer.WriteString(`{"jsonrpc":"2.0","id":999999,"result":{}}` + "\n")
		_ = c.writer.Flush()
		return nil, c.waitForHostClose()
	case "memory":
		probe := make([]byte, 1400<<20)
		for i := 0; i < len(probe); i += 4096 {
			probe[i] = 1
		}
		return map[string]any{"allocated": len(probe), "mark": probe[0]}, nil
	case "overlap":
		flag := "busy"
		_, statErr := os.Stat(flag)
		overlapped := statErr == nil
		if !overlapped {
			if err := os.WriteFile(flag, []byte("1"), 0600); err != nil {
				return nil, &helperRPCError{Code: "overlap_marker", Message: err.Error()}
			}
			time.Sleep(time.Duration(delayMs) * time.Millisecond)
			_ = os.Remove(flag)
		}
		return map[string]any{"mode": "ok", "overlap": overlapped, "marker": marker}, nil
	default:
		return map[string]any{"mode": "ok", "marker": marker}, nil
	}
}

// waitForHostClose blocks until the host kills this process or closes stdin;
// it must never let the helper reply after writing an intentionally bad line.
func (c *helperConn) waitForHostClose() *helperRPCError {
	time.Sleep(5 * time.Second)
	return &helperRPCError{Code: "host_timeout", Message: "host did not close"}
}

func runWebPluginHelper() error {
	started := fmt.Sprintf("%d\n", os.Getpid())
	file, err := os.OpenFile(filepath.Join(".", "started.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(started); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	conn := &helperConn{reader: bufio.NewReaderSize(os.Stdin, 64<<10), writer: bufio.NewWriter(os.Stdout)}
	for {
		line, err := conn.reader.ReadBytes('\n')
		if err != nil {
			return nil
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var request struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &request); err != nil || request.JSONRPC != "2.0" || len(request.ID) == 0 {
			return errors.New("invalid host request")
		}
		var result any
		var rpcErr *helperRPCError
		switch request.Method {
		case "initialize":
			var init struct {
				Protocol int `json:"protocol"`
			}
			if json.Unmarshal(request.Params, &init) != nil || init.Protocol != 1 {
				rpcErr = &helperRPCError{Code: "unsupported_protocol", Message: "unsupported protocol"}
			} else {
				result = map[string]any{"protocol": 1}
			}
		case "invoke":
			result, rpcErr = conn.handleInvoke(request.Params)
		default:
			rpcErr = &helperRPCError{Code: "method_not_found", Message: "unknown method"}
		}
		response := map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(request.ID)}
		if rpcErr != nil {
			response["error"] = rpcErr
		} else {
			if result == nil {
				result = map[string]any{}
			}
			response["result"] = result
		}
		encoded, err := json.Marshal(response)
		if err != nil {
			return err
		}
		if _, err := conn.writer.Write(append(encoded, '\n')); err != nil {
			return nil
		}
		if err := conn.writer.Flush(); err != nil {
			return nil
		}
	}
}

func testPluginManifest(timeoutMs int) string {
	return fmt.Sprintf(`{
  "name": "测试插件",
  "version": "1.2.3",
  "apiVersion": 1,
  "description": "用于验证插件协议与故障隔离的本地测试插件。",
  "exec": "plugin.sh",
  "timeoutMs": %d,
  "config": [
    {"id": "label", "label": "站点标签", "type": "text", "default": "default-label"},
    {"id": "eventMode", "label": "事件模式", "type": "select", "default": "ok", "choices": [{"value": "ok", "label": "正常"}, {"value": "crash", "label": "崩溃"}]}
  ],
  "secrets": [
    {"id": "token", "label": "访问令牌", "description": "仅传给插件进程。"}
  ],
  "capabilities": [
    {
      "id": "cards", "kind": "cards.list", "version": 1, "label": "测试卡片", "description": "测试用只读卡片。",
      "input": [
        {"id": "mode", "label": "模式", "type": "select", "default": "ok", "choices": [
          {"value": "ok", "label": "正常"}, {"value": "crash", "label": "崩溃"}, {"value": "sleep", "label": "超时"},
          {"value": "invalid", "label": "无效数据"}, {"value": "malformed", "label": "无效协议"}, {"value": "oversize", "label": "超大响应"},
          {"value": "wrongid", "label": "错误编号"}, {"value": "memory", "label": "内存"}, {"value": "overlap", "label": "并发"}
        ]},
        {"id": "delayMs", "label": "延迟毫秒", "type": "number", "min": 0, "max": 3000, "default": 0},
        {"id": "count", "label": "数量", "type": "number", "integer": true, "min": 1, "max": 60, "default": 2},
        {"id": "marker", "label": "标记", "type": "text", "default": ""}
      ]
    },
    {
      "id": "json", "kind": "json.read", "version": 1, "label": "测试 JSON",
      "input": [
        {"id": "mode", "label": "模式", "type": "select", "default": "ok", "choices": [
          {"value": "ok", "label": "正常"}, {"value": "crash", "label": "崩溃"}, {"value": "sleep", "label": "超时"},
          {"value": "invalid", "label": "无效数据"}, {"value": "malformed", "label": "无效协议"}, {"value": "oversize", "label": "超大响应"},
          {"value": "wrongid", "label": "错误编号"}, {"value": "memory", "label": "内存"}, {"value": "overlap", "label": "并发"},
          {"value": "counter", "label": "计数"}, {"value": "storage_error", "label": "存储错误"}
        ]},
        {"id": "delayMs", "label": "延迟毫秒", "type": "number", "min": 0, "max": 3000, "default": 0},
        {"id": "marker", "label": "标记", "type": "text", "default": ""}
      ]
    },
    {"id": "stats", "kind": "json.read", "version": 1, "label": "事件统计"},
    {"id": "record", "kind": "event.handler", "version": 1, "label": "记录事件"}
  ],
  "events": [
    {"type": "post.published", "capability": "record"},
    {"type": "post.updated", "capability": "record"},
    {"type": "post.unpublished", "capability": "record"}
  ],
  "api": [
    {"id": "cards", "capability": "cards"},
    {"id": "json", "capability": "json"},
    {"id": "stats", "capability": "stats"}
  ]
}`, timeoutMs)
}

func helperScriptContent(t *testing.T) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quoted := "'" + strings.ReplaceAll(binary, "'", `'\''`) + "'"
	return "#!/bin/sh\nOB_WEB_PLUGIN_HELPER=1 exec " + quoted + " -test.run=^TestWebPluginHelper$\n"
}

// installTestPlugin writes a plugin directory into <data>/plugins/<id>.
func installTestPlugin(t *testing.T, data, id string, timeoutMs int) {
	t.Helper()
	dir := filepath.Join(data, "plugins", id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(testPluginManifest(timeoutMs)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.sh"), []byte(helperScriptContent(t)), 0755); err != nil {
		t.Fatal(err)
	}
}

func removeTestPlugin(t *testing.T, data, id string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(data, "plugins", id)); err != nil {
		t.Fatal(err)
	}
}

func pluginStoreDir(t *testing.T, data string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(data, "publications", "*"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("publication store dirs: %v %v", matches, err)
	}
	return matches[0]
}

func pluginStartedLog(t *testing.T, data, id string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(pluginStoreDir(t, data), "plugins", id, "started.log"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func pluginInvokedCount(t *testing.T, data, id string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(pluginStoreDir(t, data), "plugins", id, "invoked.log"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Fields(string(raw)))
}

func pluginStartedPIDs(t *testing.T, data, id string) []int {
	t.Helper()
	var pids []int
	for _, line := range strings.Fields(pluginStartedLog(t, data, id)) {
		var pid int
		if _, err := fmt.Sscanf(line, "%d", &pid); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}
