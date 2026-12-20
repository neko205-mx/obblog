// Package pluginrpc runs one administrator-installed plugin process for a site
// and talks to it with newline-delimited JSON-RPC messages over stdio.
//
// The runtime treats plugin output as untrusted data. Calls are serialized per
// process, bounded by a manifest timeout and response size, and the child runs
// in its own process group with OS resource limits. A crashed, timed-out or
// misbehaving process is killed and respawned on the next call.
package pluginrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const ProtocolVersion = 1

// Limits are applied to the plugin process after it starts, before the first
// request is written. Zero values leave the corresponding OS limit unchanged.
type Limits struct {
	MemoryBytes uint64
	CPUSeconds  uint64
	FileBytes   uint64
	OpenFiles   uint64
	MaxRequest  int
	MaxResponse int
}

const (
	defaultMaxRequest  = 256 << 10
	defaultMaxResponse = 512 << 10
)

// RPCError is an error returned by the plugin for one call. It does not kill
// the process; the plugin remains available for later calls.
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	code, message := strings.TrimSpace(e.Code), strings.TrimSpace(e.Message)
	switch {
	case code != "" && message != "":
		return code + ": " + message
	case code != "":
		return code
	default:
		return message
	}
}

var (
	ErrTimeout  = errors.New("插件调用超时")
	ErrClosed   = errors.New("插件进程已关闭")
	ErrProtocol = errors.New("插件协议错误")
)

// HostHandler answers plugin-initiated requests such as the controlled storage
// API. Returning an RPCError reports it to the plugin without killing it.
type HostHandler func(method string, params json.RawMessage) (any, *RPCError)

type Config struct {
	Path    string
	Dir     string
	Env     []string
	Timeout time.Duration
	Limits  Limits
	Host    HostHandler
}

// Client manages one plugin process. It is safe for concurrent use; calls are
// serialized so a plugin never handles overlapping invocations.
type Client struct {
	cfg Config
	sem chan struct{}

	mu      sync.Mutex
	proc    *process
	closed  bool
	lastErr string
}

func NewClient(cfg Config) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Second
	}
	if cfg.Limits.MaxRequest <= 0 {
		cfg.Limits.MaxRequest = defaultMaxRequest
	}
	if cfg.Limits.MaxResponse <= 0 {
		cfg.Limits.MaxResponse = defaultMaxResponse
	}
	return &Client{cfg: cfg, sem: make(chan struct{}, 1)}
}

// Invoke sends one capability invocation with the configured timeout.
func (c *Client) Invoke(ctx context.Context, params any) (json.RawMessage, error) {
	return c.call(ctx, "invoke", params, c.cfg.Timeout)
}

func (c *Client) call(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	if timeout <= 0 {
		timeout = c.cfg.Timeout
	}
	// Waiting for a busy plugin is part of the caller's deadline.
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-c.sem }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	if timeout <= 0 {
		return nil, ErrTimeout
	}
	p, err := c.process(ctx, timeout)
	if err != nil {
		c.recordError(err)
		return nil, err
	}
	result, err := p.call(ctx, method, params, timeout)
	if err != nil {
		c.recordError(err)
		return nil, err
	}
	c.recordError(nil)
	return result, nil
}

func (c *Client) process(ctx context.Context, timeout time.Duration) (*process, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, ErrClosed
	}
	if c.proc != nil && !c.proc.dead() {
		p := c.proc
		c.mu.Unlock()
		return p, nil
	}
	p, err := startProcess(c.cfg)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	c.proc = p
	c.mu.Unlock()

	ack, err := p.call(ctx, "initialize", map[string]any{"protocol": ProtocolVersion}, timeout)
	if err == nil {
		var result struct {
			Protocol int `json:"protocol"`
		}
		if json.Unmarshal(ack, &result) != nil || result.Protocol != ProtocolVersion {
			err = fmt.Errorf("%w：插件不支持协议版本 %d", ErrProtocol, ProtocolVersion)
		}
	}
	if err != nil {
		c.drop(p, err)
		return nil, err
	}
	c.mu.Lock()
	if c.closed || c.proc != p {
		c.mu.Unlock()
		p.shutdown(ErrClosed)
		return nil, ErrClosed
	}
	c.mu.Unlock()
	return p, nil
}

func (c *Client) drop(p *process, cause error) {
	c.mu.Lock()
	if c.proc == p {
		c.proc = nil
	}
	c.mu.Unlock()
	p.shutdown(cause)
}

func (c *Client) recordError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.lastErr = ""
		return
	}
	message := err.Error()
	if len(message) > 300 {
		message = message[:300]
	}
	c.lastErr = message
}

// LastError returns the last call or process error for admin diagnostics.
func (c *Client) LastError() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErr
}

func (c *Client) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.proc != nil && !c.proc.dead()
}

// Close stops the plugin process and rejects later calls.
func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	p := c.proc
	c.proc = nil
	c.mu.Unlock()
	if p != nil {
		p.shutdown(ErrClosed)
	}
}

type incoming struct {
	id     int64
	result json.RawMessage
	err    *RPCError
}

type process struct {
	cmd     *exec.Cmd
	stdin   *os.File
	stdout  *os.File
	writeMu sync.Mutex
	host    HostHandler
	stderr  *boundedBuffer
	limits  Limits

	finished chan struct{}
	doneOnce sync.Once
	deathMu  sync.Mutex
	deathErr error

	nextID     atomic.Int64
	responseCh chan incoming
}

func startProcess(cfg Config) (*process, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("无法创建插件管道：%w", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, fmt.Errorf("无法创建插件管道：%w", err)
	}
	stderr := &boundedBuffer{limit: 4096}
	cmd := exec.Command(cfg.Path)
	cmd.Dir = cfg.Dir
	cmd.Env = cfg.Env
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = stderr
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, fmt.Errorf("无法启动插件进程：%w", err)
	}
	inR.Close()
	outW.Close()
	if err := applyProcessLimits(cmd.Process.Pid, cfg.Limits); err != nil {
		killProcessGroup(cmd)
		_ = cmd.Wait()
		inW.Close()
		outR.Close()
		return nil, fmt.Errorf("无法设置插件资源限制：%w", err)
	}
	p := &process{
		cmd: cmd, stdin: inW, stdout: outR, host: cfg.Host, stderr: stderr, limits: cfg.Limits,
		finished: make(chan struct{}), responseCh: make(chan incoming, 1),
	}
	go p.readLoop()
	go func() {
		err := cmd.Wait()
		cause := error(ErrClosed)
		if err != nil {
			cause = fmt.Errorf("插件进程已退出：%v", err)
		}
		p.terminate(cause, false)
	}()
	return p, nil
}

func (p *process) dead() bool {
	select {
	case <-p.finished:
		return true
	default:
		return false
	}
}

func (p *process) death() error {
	p.deathMu.Lock()
	defer p.deathMu.Unlock()
	if p.deathErr == nil {
		return ErrClosed
	}
	return p.deathErr
}

// terminate records the first cause and releases pipes. When kill is set the
// whole process group is killed; the Wait goroutine reaps the child.
func (p *process) terminate(cause error, kill bool) {
	p.doneOnce.Do(func() {
		p.deathMu.Lock()
		p.deathErr = cause
		p.deathMu.Unlock()
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
		if kill {
			killProcessGroup(p.cmd)
		}
		close(p.finished)
	})
}

func (p *process) shutdown(cause error) {
	p.terminate(cause, true)
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *process) call(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	if p.dead() {
		return nil, p.death()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := p.nextID.Add(1)
	request := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("编码插件请求：%w", err)
	}
	if len(raw)+1 > p.limits.MaxRequest {
		return nil, errors.New("插件请求超过大小限制")
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if !time.Now().Before(deadline) {
		return nil, ErrTimeout
	}
	if err := p.writeLine(append(raw, '\n'), time.Until(deadline)); err != nil {
		p.terminate(fmt.Errorf("无法写入插件请求：%w", err), true)
		return nil, errors.New("插件进程无法接收请求")
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case msg := <-p.responseCh:
		if msg.id != id {
			cause := fmt.Errorf("%w：响应编号不匹配", ErrProtocol)
			p.terminate(cause, true)
			return nil, cause
		}
		if msg.err != nil {
			return nil, msg.err
		}
		return msg.result, nil
	case <-p.finished:
		return nil, p.death()
	case <-ctx.Done():
		p.terminate(ErrTimeout, true)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, ErrTimeout
		}
		return nil, ctx.Err()
	case <-timer.C:
		p.terminate(ErrTimeout, true)
		return nil, ErrTimeout
	}
}

func (p *process) writeLine(line []byte, timeout time.Duration) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if timeout <= 0 {
		return ErrTimeout
	}
	if p.stdin == nil {
		return ErrClosed
	}
	_ = p.stdin.SetWriteDeadline(time.Now().Add(timeout))
	_, err := p.stdin.Write(line)
	return err
}

func (p *process) readLoop() {
	reader := bufio.NewReaderSize(p.stdout, 64<<10)
	for {
		line, tooLong, err := readBoundedLine(reader, p.limits.MaxResponse)
		if tooLong {
			p.terminate(errors.New("插件响应超过大小限制"), true)
			return
		}
		if err != nil {
			if p.dead() {
				return
			}
			p.terminate(errors.New("插件进程已退出"), true)
			return
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		p.handleLine(line)
		if p.dead() {
			return
		}
	}
}

func readBoundedLine(reader *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	buf := make([]byte, 0, 4096)
	for {
		fragment, readErr := reader.ReadSlice('\n')
		if len(buf)+len(fragment) > limit {
			return nil, true, nil
		}
		buf = append(buf, fragment...)
		if readErr == nil {
			return buf, false, nil
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(readErr, io.EOF) && len(buf) == 0 {
			return nil, false, io.EOF
		}
		if errors.Is(readErr, io.EOF) {
			return buf, false, io.ErrUnexpectedEOF
		}
		return nil, false, readErr
	}
}

func (p *process) handleLine(line []byte) {
	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(line, &envelope); err != nil || envelope.JSONRPC != "2.0" {
		p.terminate(fmt.Errorf("%w：无效的消息格式", ErrProtocol), true)
		return
	}
	if envelope.Method != "" {
		if len(bytes.TrimSpace(envelope.ID)) == 0 {
			p.terminate(fmt.Errorf("%w：插件请求缺少编号", ErrProtocol), true)
			return
		}
		result, rpcErr := p.hostRequest(envelope.Method, envelope.Params)
		response := append([]byte(`{"jsonrpc":"2.0","id":`), bytes.TrimSpace(envelope.ID)...)
		if rpcErr != nil {
			payload, _ := json.Marshal(rpcErr)
			response = append(response, `,"error":`...)
			response = append(response, payload...)
		} else {
			if result == nil {
				result = map[string]any{}
			}
			payload, err := json.Marshal(result)
			if err != nil {
				payload, _ = json.Marshal(&RPCError{Code: "internal", Message: "插件宿主响应无法编码"})
				response = append(response, `,"error":`...)
				response = append(response, payload...)
			} else {
				response = append(response, `,"result":`...)
				response = append(response, payload...)
			}
		}
		response = append(response, '}', '\n')
		if len(response) > p.limits.MaxResponse {
			p.terminate(errors.New("插件宿主响应超过大小限制"), true)
			return
		}
		if err := p.writeLine(response, p.limitsTimeout()); err != nil {
			p.terminate(errors.New("无法回复插件请求"), true)
		}
		return
	}
	if len(bytes.TrimSpace(envelope.ID)) == 0 {
		p.terminate(fmt.Errorf("%w：响应缺少编号", ErrProtocol), true)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(string(envelope.ID)), 10, 64)
	if err != nil {
		p.terminate(fmt.Errorf("%w：无效的响应编号", ErrProtocol), true)
		return
	}
	if envelope.Error != nil && len(bytes.TrimSpace(envelope.Result)) != 0 {
		p.terminate(fmt.Errorf("%w：响应同时包含结果和错误", ErrProtocol), true)
		return
	}
	if envelope.Error == nil && len(bytes.TrimSpace(envelope.Result)) == 0 {
		p.terminate(fmt.Errorf("%w：响应缺少结果", ErrProtocol), true)
		return
	}
	select {
	case p.responseCh <- incoming{id: id, result: envelope.Result, err: envelope.Error}:
	default:
		p.terminate(fmt.Errorf("%w：收到未请求的响应", ErrProtocol), true)
	}
}

func (p *process) hostRequest(method string, params json.RawMessage) (result any, rpcErr *RPCError) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result, rpcErr = nil, &RPCError{Code: "internal", Message: "插件宿主处理请求失败"}
		}
	}()
	if p.host == nil {
		return nil, &RPCError{Code: "method_not_found", Message: "不支持的插件请求"}
	}
	return p.host(method, params)
}

func (p *process) limitsTimeout() time.Duration {
	// Responses to plugin storage requests are small and local, but use a
	// bounded deadline so a stopped plugin cannot block the reader forever.
	return 5 * time.Second
}

type boundedBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - len(b.buf)
	if remaining > 0 {
		if len(p) < remaining {
			remaining = len(p)
		}
		b.buf = append(b.buf, p[:remaining]...)
	}
	return len(p), nil
}
