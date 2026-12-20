// Command local-playlist is an example read-only playlist/anime card plugin
// for OB Vault. It speaks newline-delimited JSON-RPC over stdin/stdout and
// uses the host's controlled storage RPC for event counts.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	protocolVersion = 1
	maxFeedBytes    = 128 << 10
)

type rpcError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type invokeParams struct {
	Capability string            `json:"capability"`
	Version    int               `json:"version"`
	Input      json.RawMessage   `json:"input"`
	Config     json.RawMessage   `json:"config"`
	Secrets    map[string]string `json:"secrets"`
}

type connection struct {
	reader *bufio.Reader
	writer *bufio.Writer
	next   int64
}

func (c *connection) callHost(method string, params any) (json.RawMessage, *rpcError) {
	c.next++
	id := fmt.Sprintf("p%d", c.next)
	message, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, &rpcError{Code: "encode_failed", Message: "无法编码宿主请求"}
	}
	if _, err = c.writer.Write(append(message, '\n')); err != nil {
		return nil, &rpcError{Code: "host_closed", Message: "宿主连接已关闭"}
	}
	if err = c.writer.Flush(); err != nil {
		return nil, &rpcError{Code: "host_closed", Message: "宿主连接已关闭"}
	}
	for {
		line, readErr := c.reader.ReadBytes('\n')
		if readErr != nil {
			return nil, &rpcError{Code: "host_closed", Message: "宿主连接已关闭"}
		}
		var response struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  json.RawMessage `json:"result"`
			Error   *rpcError       `json:"error"`
		}
		if json.Unmarshal(bytes.TrimSpace(line), &response) != nil || response.JSONRPC != "2.0" {
			return nil, &rpcError{Code: "host_protocol", Message: "宿主响应无效"}
		}
		if string(bytes.TrimSpace(response.ID)) != `"`+id+`"` {
			return nil, &rpcError{Code: "host_protocol", Message: "宿主响应编号不匹配"}
		}
		if response.Error != nil {
			return nil, response.Error
		}
		return response.Result, nil
	}
}

func (c *connection) storageGet(key string) (json.RawMessage, *rpcError) {
	result, rpcErr := c.callHost("storage.get", map[string]string{"key": key})
	if rpcErr != nil {
		return nil, rpcErr
	}
	var response struct {
		Found bool            `json:"found"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		return nil, &rpcError{Code: "storage_invalid", Message: "宿主存储响应无效"}
	}
	if !response.Found {
		return nil, nil
	}
	return response.Value, nil
}

func (c *connection) storageSet(key string, value any) *rpcError {
	raw, err := json.Marshal(value)
	if err != nil {
		return &rpcError{Code: "storage_invalid", Message: "无法编码存储值"}
	}
	_, rpcErr := c.callHost("storage.set", map[string]any{"key": key, "value": json.RawMessage(raw)})
	return rpcErr
}

func (c *connection) handleCards(params invokeParams) (any, *rpcError) {
	var input struct {
		Limit int `json:"limit"`
	}
	if len(bytes.TrimSpace(params.Input)) > 0 && json.Unmarshal(params.Input, &input) != nil {
		return nil, &rpcError{Code: "invalid_input", Message: "卡片输入无效"}
	}
	if input.Limit <= 0 {
		input.Limit = 5
	}
	if input.Limit > 20 {
		input.Limit = 20
	}
	var config struct {
		Source string `json:"source"`
	}
	if len(bytes.TrimSpace(params.Config)) > 0 && json.Unmarshal(params.Config, &config) != nil {
		return nil, &rpcError{Code: "invalid_config", Message: "插件配置无效"}
	}
	source := strings.TrimSpace(config.Source)
	if source == "" {
		return nil, &rpcError{Code: "config_missing", Message: "请先在插件设置中填写数据地址"}
	}
	if !strings.HasPrefix(source, "http://") && !strings.HasPrefix(source, "https://") {
		return nil, &rpcError{Code: "invalid_config", Message: "数据地址必须使用 http 或 https"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, &rpcError{Code: "invalid_config", Message: "数据地址无效"}
	}
	request.Header.Set("Accept", "application/json")
	if token := strings.TrimSpace(params.Secrets["token"]); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, &rpcError{Code: "upstream_unreachable", Message: "无法读取数据地址"}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &rpcError{Code: "upstream_status", Message: fmt.Sprintf("数据地址返回 HTTP %d", response.StatusCode)}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxFeedBytes+1))
	if err != nil || len(raw) > maxFeedBytes {
		return nil, &rpcError{Code: "upstream_invalid", Message: "数据地址响应无效或超过 128 KiB"}
	}
	var feed struct {
		Items []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Image string `json:"image"`
			Meta  string `json:"meta"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &feed); err != nil || feed.Items == nil {
		return nil, &rpcError{Code: "upstream_invalid", Message: "数据地址不是有效的歌单 JSON"}
	}
	items := make([]map[string]string, 0, min(input.Limit, len(feed.Items)))
	for i, item := range feed.Items {
		if i >= input.Limit {
			break
		}
		items = append(items, map[string]string{"title": item.Title, "url": item.URL, "image": item.Image, "meta": item.Meta})
	}
	return map[string]any{"items": items}, nil
}

type eventCounts struct {
	Published   int `json:"published"`
	Updated     int `json:"updated"`
	Unpublished int `json:"unpublished"`
}

func (c *connection) readCounts() (eventCounts, *rpcError) {
	var counts eventCounts
	raw, rpcErr := c.storageGet("counts")
	if rpcErr != nil {
		return counts, rpcErr
	}
	if len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &counts); err != nil {
			return counts, &rpcError{Code: "storage_invalid", Message: "统计数据无效"}
		}
	}
	return counts, nil
}

func (c *connection) handleEvent(params invokeParams) (any, *rpcError) {
	var input struct {
		Event struct {
			Type string `json:"type"`
		} `json:"event"`
	}
	if json.Unmarshal(params.Input, &input) != nil || input.Event.Type == "" {
		return nil, &rpcError{Code: "invalid_input", Message: "缺少事件数据"}
	}
	counts, rpcErr := c.readCounts()
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch input.Event.Type {
	case "post.published":
		counts.Published++
	case "post.updated":
		counts.Updated++
	case "post.unpublished":
		counts.Unpublished++
	default:
		return map[string]any{}, nil
	}
	if rpcErr = c.storageSet("counts", counts); rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{}, nil
}

func (c *connection) handleStats() (any, *rpcError) {
	counts, rpcErr := c.readCounts()
	if rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"published": counts.Published, "updated": counts.Updated, "unpublished": counts.Unpublished}, nil
}

func (c *connection) handleInvoke(params invokeParams) (any, *rpcError) {
	switch params.Capability {
	case "playlist.read":
		return c.handleCards(params)
	case "stats.read":
		return c.handleStats()
	case "stats.record":
		return c.handleEvent(params)
	default:
		return nil, &rpcError{Code: "unknown_capability", Message: "不支持的能力"}
	}
}

func (c *connection) serve() error {
	for {
		line, err := c.reader.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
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
			return errors.New("无效的宿主消息")
		}
		var result any
		var rpcErr *rpcError
		switch request.Method {
		case "initialize":
			var init struct {
				Protocol int `json:"protocol"`
			}
			if json.Unmarshal(request.Params, &init) != nil || init.Protocol != protocolVersion {
				rpcErr = &rpcError{Code: "unsupported_protocol", Message: "插件仅支持协议版本 1"}
			} else {
				result = map[string]any{"protocol": protocolVersion}
			}
		case "invoke":
			var params invokeParams
			if json.Unmarshal(request.Params, &params) != nil {
				rpcErr = &rpcError{Code: "invalid_params", Message: "无法解析调用参数"}
			} else {
				result, rpcErr = c.handleInvoke(params)
			}
		default:
			rpcErr = &rpcError{Code: "method_not_found", Message: "不支持的方法"}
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
		if _, err = c.writer.Write(append(encoded, '\n')); err != nil {
			return err
		}
		if err = c.writer.Flush(); err != nil {
			return err
		}
	}
}

func main() {
	conn := &connection{reader: bufio.NewReaderSize(os.Stdin, 64<<10), writer: bufio.NewWriter(os.Stdout)}
	if err := conn.serve(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
