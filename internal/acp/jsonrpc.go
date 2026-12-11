package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

// errConnClosed reports a request that cannot complete because the agent's
// stdout ended (the process exited or closed the stream).
var errConnClosed = errors.New("acp: agent connection closed")

// rpcError is a JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if len(e.Data) > 0 && string(e.Data) != jsonNull {
		return fmt.Sprintf("%s (code %d): %s", e.Message, e.Code, e.Data)
	}
	return fmt.Sprintf("%s (code %d)", e.Message, e.Code)
}

const (
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	jsonrpcVersion    = "2.0"
	jsonNull          = "null"
)

// rpcMessage is any JSON-RPC 2.0 frame. Agents may use numeric or string IDs.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcRequest is an outgoing request; without an ID it is a notification.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  any             `json:"params"`
}

// rpcReply answers an agent request with exactly one of result and error.
type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcHandler receives the agent's notifications and requests. notify runs on
// the read loop, in wire order, and must not block. request runs on its own
// goroutine owned by the connection.
type rpcHandler interface {
	notify(method string, params json.RawMessage)
	request(ctx context.Context, method string, params json.RawMessage) (any, *rpcError)
}

// conn is a newline-delimited JSON-RPC 2.0 peer over an agent's stdio.
type conn struct {
	w       io.Writer
	wmu     sync.Mutex
	next    atomic.Int64
	handler rpcHandler

	mu      sync.Mutex
	pending map[string]chan rpcMessage
	closed  bool
	// replyErr is the first reply the agent could not be sent, reported with
	// the agent's exit because it usually explains it.
	replyErr error

	requests sync.WaitGroup
}

func newConn(w io.Writer, handler rpcHandler) *conn {
	return &conn{w: w, handler: handler, pending: map[string]chan rpcMessage{}}
}

// serve reads frames until r ends, runs finish before failing every pending
// call, and waits for request handlers started here before returning.
func (c *conn) serve(ctx context.Context, r io.Reader, finish func()) {
	reader := bufio.NewReaderSize(r, 1<<16)
	for {
		line, err := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			c.dispatch(ctx, trimmed)
		}
		if err != nil {
			break
		}
	}
	if finish != nil {
		finish()
	}
	c.mu.Lock()
	c.closed = true
	pending := c.pending
	c.pending = map[string]chan rpcMessage{}
	c.mu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
	c.requests.Wait()
}

func (c *conn) dispatch(ctx context.Context, line []byte) {
	var message rpcMessage
	if err := json.Unmarshal(line, &message); err != nil {
		return // agents may print non-protocol noise; it is not a frame
	}
	switch {
	case message.Method != "" && len(message.ID) > 0:
		c.requests.Add(1)
		go func() {
			defer c.requests.Done()
			result, failure := c.handler.request(ctx, message.Method, message.Params)
			reply := rpcReply{JSONRPC: jsonrpcVersion, ID: message.ID, Result: result, Error: failure}
			if failure != nil {
				reply.Result = nil
			}
			if err := c.write(reply); err != nil {
				c.mu.Lock()
				if c.replyErr == nil {
					c.replyErr = err
				}
				c.mu.Unlock()
			}
		}()
	case message.Method != "":
		c.handler.notify(message.Method, message.Params)
	case len(message.ID) > 0:
		key := string(bytes.TrimSpace(message.ID))
		c.mu.Lock()
		ch := c.pending[key]
		delete(c.pending, key)
		c.mu.Unlock()
		if ch != nil {
			ch <- message
		}
	}
}

func (c *conn) write(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("acp: encode frame: %w", err)
	}
	data = append(data, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.w.Write(data); err != nil {
		return fmt.Errorf("acp: write frame: %w", err)
	}
	return nil
}

// call sends a request and decodes its result into result (when non-nil).
// Cancelling ctx abandons the wait; the agent may still answer later.
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	id := strconv.FormatInt(c.next.Add(1), 10)
	ch := make(chan rpcMessage, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errConnClosed
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.write(rpcRequest{JSONRPC: jsonrpcVersion, ID: json.RawMessage(id), Method: method, Params: params}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("acp: %s: %w", method, ctx.Err())
	case reply, ok := <-ch:
		if !ok {
			return fmt.Errorf("acp: %s: %w", method, errConnClosed)
		}
		if reply.Error != nil {
			return fmt.Errorf("acp: %s: %w", method, reply.Error)
		}
		if result == nil || len(reply.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(reply.Result, result); err != nil {
			return fmt.Errorf("acp: decode %s result: %w", method, err)
		}
		return nil
	}
}

func (c *conn) notify(method string, params any) error {
	return c.write(rpcRequest{JSONRPC: jsonrpcVersion, Method: method, Params: params})
}

// replyFailure is the first reply that could not be written, if any.
func (c *conn) replyFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.replyErr
}
