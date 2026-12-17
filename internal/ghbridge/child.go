package ghbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// child is one running github-mcp-server, spoken to over stdio with
// newline-delimited JSON-RPC.
type child struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	wmu   sync.Mutex

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcMsg
	done    chan struct{}
	doneErr error
}

const protocolVersion = "2025-03-26"

func startChild(path, token string, readOnly bool, stderr io.Writer) (*child, error) {
	args := []string{"stdio"}
	if readOnly {
		args = append(args, "--read-only")
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(), "GITHUB_PERSONAL_ACCESS_TOKEN="+token)
	cmd.Stderr = stderr
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start github-mcp-server: %w", err)
	}
	c := &child{cmd: cmd, stdin: stdin, pending: map[int64]chan rpcMsg{}, done: make(chan struct{})}
	go c.readLoop(stdout)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = c.call(ctx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "DataGate", "version": "1"},
	})
	if err == nil {
		err = c.send(rpcMsg{JSONRPC: "2.0", Method: "notifications/initialized"})
	}
	if err != nil {
		c.close()
		return nil, fmt.Errorf("github-mcp-server did not start: %w", err)
	}
	return c, nil
}

func (c *child) dead() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *child) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return
	default:
	}
	c.doneErr = err
	close(c.done)
}

func (c *child) close() {
	c.fail(fmt.Errorf("github-mcp-server was stopped"))
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
}

func (c *child) send(m rpcMsg) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.stdin.Write(data)
	return err
}

func (c *child) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return nil, c.doneErr
	default:
	}
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMsg, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.send(rpcMsg{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: p}); err != nil {
		return nil, err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, fmt.Errorf("github-mcp-server: %s", m.Error.Message)
		}
		return m.Result, nil
	case <-c.done:
		return nil, c.doneErr
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *child) readLoop(out io.Reader) {
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64*1024), 64<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if m.Method != "" {
			if len(m.ID) > 0 { // a request from the server to us
				resp := rpcMsg{JSONRPC: "2.0", ID: m.ID}
				if m.Method == "ping" {
					resp.Result = json.RawMessage("{}")
				} else {
					resp.Error = &rpcError{Code: -32601, Message: "method not supported"}
				}
				_ = c.send(resp)
			}
			continue // notifications are ignored
		}
		id, err := strconv.ParseInt(string(m.ID), 10, 64)
		if err != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		c.mu.Unlock()
		if ch != nil {
			select {
			case ch <- m:
			default:
			}
		}
	}
	err := c.cmd.Wait()
	if err == nil {
		err = fmt.Errorf("exited")
	}
	c.fail(fmt.Errorf("github-mcp-server stopped: %v", err))
}
