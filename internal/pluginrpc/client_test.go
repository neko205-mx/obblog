package pluginrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRPCProcessHelper(t *testing.T) {
	if os.Getenv("PLUGINRPC_HELPER") != "1" {
		return
	}
	if err := runRPCProcessHelper(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runRPCProcessHelper() error {
	reader := bufio.NewReaderSize(os.Stdin, 64<<10)
	writer := bufio.NewWriter(os.Stdout)
	var storageNext int
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return nil
		}
		line = []byte(strings.TrimSpace(string(line)))
		if len(line) == 0 {
			continue
		}
		var request struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &request); err != nil || request.JSONRPC != "2.0" {
			return errors.New("bad request")
		}
		write := func(payload map[string]any) error {
			payload["jsonrpc"] = "2.0"
			payload["id"] = json.RawMessage(request.ID)
			encoded, err := json.Marshal(payload)
			if err != nil {
				return err
			}
			if _, err := writer.Write(append(encoded, '\n')); err != nil {
				return err
			}
			return writer.Flush()
		}
		writeError := func(code, message string) error {
			return write(map[string]any{"error": &RPCError{Code: code, Message: message}})
		}
		switch request.Method {
		case "initialize":
			if err := write(map[string]any{"result": map[string]any{"protocol": ProtocolVersion}}); err != nil {
				return err
			}
		case "invoke":
			var params struct {
				Mode    string `json:"mode"`
				DelayMs int    `json:"delayMs"`
				Echo    any    `json:"echo"`
			}
			if err := json.Unmarshal(request.Params, &params); err != nil {
				if err := writeError("invalid_params", "bad params"); err != nil {
					return err
				}
				continue
			}
			switch params.Mode {
			case "ok":
				if err := write(map[string]any{"result": map[string]any{"ok": true, "echo": params.Echo}}); err != nil {
					return err
				}
			case "sleep":
				time.Sleep(time.Duration(params.DelayMs) * time.Millisecond)
				if err := write(map[string]any{"result": map[string]any{"ok": true, "slept": params.DelayMs}}); err != nil {
					return err
				}
			case "crash":
				os.Exit(7)
			case "malformed":
				_, _ = writer.WriteString("{not json\n")
				_ = writer.Flush()
			case "oversize":
				_, _ = writer.WriteString(`{"jsonrpc":"2.0","id":` + string(request.ID) + `,"result":{"data":"` + strings.Repeat("x", 4096) + `"}}` + "\n")
				_ = writer.Flush()
			case "wrongid":
				_, _ = writer.WriteString(`{"jsonrpc":"2.0","id":999999,"result":{}}` + "\n")
				_ = writer.Flush()
			case "error":
				if err := writeError("bad_thing", "failed on purpose"); err != nil {
					return err
				}
			case "storage":
				storageNext++
				id := fmt.Sprintf("h%d", storageNext)
				requestLine, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "storage.get", "params": map[string]string{"key": "a"}})
				if _, err := writer.Write(append(requestLine, '\n')); err != nil {
					return err
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				responseLine, err := reader.ReadBytes('\n')
				if err != nil {
					return err
				}
				var hostResponse struct {
					JSONRPC string          `json:"jsonrpc"`
					ID      json.RawMessage `json:"id"`
					Result  json.RawMessage `json:"result"`
					Error   *RPCError       `json:"error"`
				}
				if err := json.Unmarshal([]byte(strings.TrimSpace(string(responseLine))), &hostResponse); err != nil {
					return err
				}
				if hostResponse.Error != nil {
					if err := writeError(hostResponse.Error.Code, hostResponse.Error.Message); err != nil {
						return err
					}
					continue
				}
				var result map[string]any
				_ = json.Unmarshal(hostResponse.Result, &result)
				if err := write(map[string]any{"result": map[string]any{"host": result}}); err != nil {
					return err
				}
			case "overlap":
				flag := filepath.Join(".", "busy")
				_, statErr := os.Stat(flag)
				overlapped := statErr == nil
				if !overlapped {
					if err := os.WriteFile(flag, []byte("1"), 0600); err != nil {
						return err
					}
					time.Sleep(time.Duration(params.DelayMs) * time.Millisecond)
					_ = os.Remove(flag)
				}
				if err := write(map[string]any{"result": map[string]any{"overlap": overlapped}}); err != nil {
					return err
				}
			case "memory":
				probe := make([]byte, 1400<<20)
				for i := 0; i < len(probe); i += 4096 {
					probe[i] = 1
				}
				if err := write(map[string]any{"result": map[string]any{"allocated": len(probe), "mark": probe[0]}}); err != nil {
					return err
				}
			default:
				if err := writeError("unknown_mode", "unknown mode"); err != nil {
					return err
				}
			}
		default:
			if err := writeError("method_not_found", "unknown method"); err != nil {
				return err
			}
		}
	}
}

func helperScript(t *testing.T) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quoted := "'" + strings.ReplaceAll(binary, "'", `'\''`) + "'"
	dir := t.TempDir()
	path := filepath.Join(dir, "helper.sh")
	script := "#!/bin/sh\nPLUGINRPC_HELPER=1 exec " + quoted + " -test.run=^TestRPCProcessHelper$\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func testClient(t *testing.T, configure func(*Config)) *Client {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{
		Path: helperScript(t), Dir: dir, Env: []string{"PATH=/usr/bin:/bin"}, Timeout: 2 * time.Second,
		Host: func(method string, params json.RawMessage) (any, *RPCError) {
			switch method {
			case "storage.get":
				return map[string]any{"found": true, "value": "stored-value"}, nil
			case "storage.set":
				return nil, &RPCError{Code: "storage_full", Message: "full"}
			default:
				return nil, &RPCError{Code: "method_not_found", Message: "unsupported"}
			}
		},
	}
	if configure != nil {
		configure(&cfg)
	}
	client := NewClient(cfg)
	t.Cleanup(client.Close)
	return client
}

func TestClientCallsHostAndSurvivesPluginErrors(t *testing.T) {
	client := testClient(t, nil)
	ctx := context.Background()
	result, err := client.Invoke(ctx, map[string]any{"mode": "ok", "echo": "hello"})
	if err != nil || !strings.Contains(string(result), `"hello"`) {
		t.Fatalf("ok call: %s %v", result, err)
	}
	result, err = client.Invoke(ctx, map[string]any{"mode": "storage"})
	if err != nil || !strings.Contains(string(result), "stored-value") {
		t.Fatalf("storage host call: %s %v", result, err)
	}
	_, err = client.Invoke(ctx, map[string]any{"mode": "error"})
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != "bad_thing" {
		t.Fatalf("plugin error not preserved: %v", err)
	}
	result, err = client.Invoke(ctx, map[string]any{"mode": "ok"})
	if err != nil || !strings.Contains(string(result), `"ok":true`) {
		t.Fatalf("process did not survive plugin error: %s %v", result, err)
	}
	if !client.Running() {
		t.Fatal("client should report a running process")
	}
}

func TestClientTimeoutCrashMalformedAndOversize(t *testing.T) {
	client := testClient(t, func(cfg *Config) {
		cfg.Timeout = 150 * time.Millisecond
		cfg.Limits.MaxResponse = 1024
	})
	ctx := context.Background()
	for name, params := range map[string]map[string]any{
		"timeout":   {"mode": "sleep", "delayMs": 2000},
		"crash":     {"mode": "crash"},
		"malformed": {"mode": "malformed"},
		"oversize":  {"mode": "oversize"},
		"wrongid":   {"mode": "wrongid"},
	} {
		start := time.Now()
		_, err := client.Invoke(ctx, params)
		if err == nil {
			t.Fatalf("%s accepted", name)
		}
		if name == "timeout" && (!errors.Is(err, ErrTimeout) || time.Since(start) > time.Second) {
			t.Fatalf("timeout took %v: %v", time.Since(start), err)
		}
		// Each failure must leave a fresh process available for the next call.
		result, okErr := client.Invoke(ctx, map[string]any{"mode": "ok"})
		if okErr != nil || !strings.Contains(string(result), `"ok":true`) {
			t.Fatalf("recovery after %s failed: %s %v", name, result, okErr)
		}
	}
}

func TestClientSerializesConcurrentCalls(t *testing.T) {
	client := testClient(t, nil)
	ctx := context.Background()
	var wg sync.WaitGroup
	results := make(chan string, 3)
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := client.Invoke(ctx, map[string]any{"mode": "overlap", "delayMs": 80})
			if err != nil {
				errs <- err
				return
			}
			results <- string(raw)
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	count := 0
	for result := range results {
		count++
		if !strings.Contains(result, `"overlap":false`) {
			t.Fatalf("plugin calls overlapped: %s", result)
		}
	}
	if count != 3 {
		t.Fatalf("got %d results", count)
	}
}

func TestClientMemoryLimitLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_AS is applied on Linux")
	}
	client := testClient(t, func(cfg *Config) {
		cfg.Timeout = 3 * time.Second
		cfg.Limits.MemoryBytes = 2 << 30
	})
	ctx := context.Background()
	start := time.Now()
	if _, err := client.Invoke(ctx, map[string]any{"mode": "memory"}); err == nil {
		t.Fatal("memory hog succeeded under 2 GiB address-space limit")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("memory limit did not stop the plugin promptly")
	}
	result, err := client.Invoke(ctx, map[string]any{"mode": "ok"})
	if err != nil || !strings.Contains(string(result), `"ok":true`) {
		t.Fatalf("client did not recover after memory failure: %s %v", result, err)
	}
}

func TestClientRejectsUnsupportedProtocol(t *testing.T) {
	// Point at an executable that exits immediately: the initialize handshake
	// must fail without leaving a process or hanging the caller.
	dir := t.TempDir()
	script := filepath.Join(dir, "exit.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	client := NewClient(Config{Path: script, Dir: dir, Env: []string{"PATH=/bin:/usr/bin"}, Timeout: time.Second})
	t.Cleanup(client.Close)
	if _, err := client.Invoke(context.Background(), map[string]any{}); err == nil {
		t.Fatal("dead plugin call succeeded")
	}
	if client.Running() {
		t.Fatal("dead plugin left running state")
	}
}
