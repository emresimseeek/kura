package program

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// rpcError represents a JSON-RPC error returned by the peer.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

type rpcResult struct {
	result json.RawMessage
	err    error
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcClient speaks line-delimited JSON-RPC over stdio pipes.
// Set includeVersion to true for JSON-RPC 2.0 peers (such as ACP) and false for
// Codex app-server, which omits the "jsonrpc" field on the wire.
type rpcClient struct {
	w              io.Writer
	includeVersion bool
	onNotify       func(method string, params json.RawMessage)
	onRequest      func(id json.RawMessage, method string, params json.RawMessage)

	writeMu sync.Mutex

	mu       sync.Mutex
	nextID   int64
	pending  map[string]chan rpcResult
	closed   bool
	closeErr error
}

func newRPCClient(
	w io.Writer,
	includeVersion bool,
	onNotify func(method string, params json.RawMessage),
	onRequest func(id json.RawMessage, method string, params json.RawMessage),
) *rpcClient {
	return &rpcClient{
		w:              w,
		includeVersion: includeVersion,
		onNotify:       onNotify,
		onRequest:      onRequest,
		pending:        make(map[string]chan rpcResult),
	}
}

func (c *rpcClient) sendJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.w.Write(b)
	return err
}

// sendRequest writes a JSON-RPC request and returns a channel that receives its response.
// Callers may wait asynchronously so streaming turns do not block other calls.
func (c *rpcClient) sendRequest(method string, params any) (string, <-chan rpcResult, error) {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return "", nil, err
		}
		rawParams = b
	}

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		return "", nil, err
	}
	c.nextID++
	idNum := c.nextID
	key := strconv.FormatInt(idNum, 10)
	ch := make(chan rpcResult, 1)
	c.pending[key] = ch
	c.mu.Unlock()

	msg := struct {
		JSONRPC string          `json:"jsonrpc,omitempty"`
		ID      int64           `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}{
		ID:     idNum,
		Method: method,
		Params: rawParams,
	}
	if c.includeVersion {
		msg.JSONRPC = "2.0"
	}

	if err := c.sendJSON(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return "", nil, err
	}
	return key, ch, nil
}

// call sends a request and waits for its matching response, ctx, or close.
func (c *rpcClient) call(ctx context.Context, method string, params any, out any) error {
	key, ch, err := c.sendRequest(method, params)
	if err != nil {
		return err
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && len(res.result) > 0 {
			if err := json.Unmarshal(res.result, out); err != nil {
				return fmt.Errorf("decode %s response: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, key)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *rpcClient) notify(method string, params any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	msg := struct {
		JSONRPC string          `json:"jsonrpc,omitempty"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}{
		Method: method,
		Params: rawParams,
	}
	if c.includeVersion {
		msg.JSONRPC = "2.0"
	}
	return c.sendJSON(msg)
}

func (c *rpcClient) reply(id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	msg := struct {
		JSONRPC string          `json:"jsonrpc,omitempty"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{
		ID:     id,
		Result: raw,
	}
	if c.includeVersion {
		msg.JSONRPC = "2.0"
	}
	return c.sendJSON(msg)
}

func (c *rpcClient) replyError(id json.RawMessage, code int, message string) error {
	msg := struct {
		JSONRPC string          `json:"jsonrpc,omitempty"`
		ID      json.RawMessage `json:"id"`
		Error   rpcError        `json:"error"`
	}{
		ID:    id,
		Error: rpcError{Code: code, Message: message},
	}
	if c.includeVersion {
		msg.JSONRPC = "2.0"
	}
	return c.sendJSON(msg)
}

// handleLine routes one JSON-RPC line. Call it from the single stdout reader goroutine.
func (c *rpcClient) handleLine(line []byte) error {
	var msg rpcMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return fmt.Errorf("invalid json-rpc line: %w", err)
	}
	hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
	switch {
	case msg.Method != "" && hasID:
		if c.onRequest != nil {
			c.onRequest(msg.ID, msg.Method, msg.Params)
		} else {
			_ = c.replyError(msg.ID, -32601, "method not supported")
		}
	case msg.Method != "":
		if c.onNotify != nil {
			c.onNotify(msg.Method, msg.Params)
		}
	case hasID:
		key := canonicalID(msg.ID)
		c.mu.Lock()
		ch := c.pending[key]
		delete(c.pending, key)
		c.mu.Unlock()
		if ch != nil {
			if msg.Error != nil {
				ch <- rpcResult{err: msg.Error}
			} else {
				ch <- rpcResult{result: msg.Result}
			}
		}
	}
	return nil
}

// close fails every pending call with err and rejects future calls.
func (c *rpcClient) close(err error) {
	if err == nil {
		err = errors.New("json-rpc connection closed")
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	pending := c.pending
	c.pending = make(map[string]chan rpcResult)
	c.mu.Unlock()
	for _, ch := range pending {
		ch <- rpcResult{err: err}
	}
}

func canonicalID(raw json.RawMessage) string {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return strconv.FormatInt(n, 10)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}
