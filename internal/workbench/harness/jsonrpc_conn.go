package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpcIDKey(raw json.RawMessage) string {
	return strings.Trim(string(raw), `" `)
}

func hasRPCRequestID(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

// jsonRPCConn manages thread-safe NDJSON writes and correlated JSON-RPC 2.0 request/response
// round-trips over a subprocess stdin pipe.
type jsonRPCConn struct {
	stdin     io.WriteCloser
	doneCh    <-chan struct{}
	errPrefix string
	closedErr string

	writeMu    sync.Mutex
	rpcMu      sync.Mutex
	rpcSeq     atomic.Uint64
	pendingRPC map[string]chan rpcMessage
	failed     bool
	failReason string
}

func newJSONRPCConn(stdin io.WriteCloser, doneCh <-chan struct{}, errPrefix, closedErr string) *jsonRPCConn {
	if errPrefix == "" {
		errPrefix = "rpc"
	}
	if closedErr == "" {
		closedErr = "rpc session closed"
	}
	return &jsonRPCConn{
		stdin:      stdin,
		doneCh:     doneCh,
		errPrefix:  errPrefix,
		closedErr:  closedErr,
		pendingRPC: make(map[string]chan rpcMessage),
	}
}

func (c *jsonRPCConn) writeJSON(payload any) error {
	if c == nil || c.stdin == nil {
		return errors.New("rpc stdin unavailable")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(raw)
	return err
}

func (c *jsonRPCConn) writeRPCError(id json.RawMessage, code int, message string) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func (c *jsonRPCConn) callRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.callRPCWithHook(ctx, method, params, nil)
}

func (c *jsonRPCConn) callRPCWithHook(
	ctx context.Context,
	method string,
	params any,
	onRegistered func(idKey string),
) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	idNum := c.rpcSeq.Add(1)
	idKey := fmt.Sprintf("%d", idNum)
	ch := make(chan rpcMessage, 1)

	c.rpcMu.Lock()
	if c.failed {
		reason := c.failReason
		c.rpcMu.Unlock()
		if reason == "" {
			reason = c.closedErr
		}
		return nil, errors.New(reason)
	}
	if c.pendingRPC == nil {
		c.pendingRPC = make(map[string]chan rpcMessage)
	}
	c.pendingRPC[idKey] = ch
	c.rpcMu.Unlock()

	if onRegistered != nil {
		onRegistered(idKey)
	}

	defer func() {
		c.rpcMu.Lock()
		delete(c.pendingRPC, idKey)
		c.rpcMu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      idNum,
		"method":  method,
		"params":  params,
	}
	if err := c.writeJSON(req); err != nil {
		return nil, err
	}

	select {
	case msg := <-ch:
		if msg.Error != nil {
			return nil, fmt.Errorf("%s %s (%d): %s", c.errPrefix, method, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.doneCh:
		return nil, errors.New(c.closedErr)
	}
}

func (c *jsonRPCConn) resolvePendingRPC(msg rpcMessage) (string, bool) {
	key := rpcIDKey(msg.ID)
	c.rpcMu.Lock()
	ch := c.pendingRPC[key]
	delete(c.pendingRPC, key)
	c.rpcMu.Unlock()
	if ch == nil {
		return key, false
	}
	select {
	case ch <- msg:
	default:
	}
	return key, true
}

func (c *jsonRPCConn) failAllPendingRPC(errMsg string) {
	if c == nil {
		return
	}
	if strings.TrimSpace(errMsg) == "" {
		errMsg = c.closedErr
	}
	c.rpcMu.Lock()
	c.failed = true
	c.failReason = errMsg
	pending := c.pendingRPC
	c.pendingRPC = make(map[string]chan rpcMessage)
	c.rpcMu.Unlock()

	errResp := rpcMessage{
		Error: &rpcError{Code: -32000, Message: errMsg},
	}
	for _, ch := range pending {
		select {
		case ch <- errResp:
		default:
		}
	}
}
