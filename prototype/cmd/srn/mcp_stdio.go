package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

type object = map[string]any

type mcpTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Schema      object `json:"inputSchema"`
}

func tool(name, description string, properties object, required ...string) mcpTool {
	schema := object{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return mcpTool{name, description, schema}
}

const paymentKeyHelp = " Generate a fresh random idempotency_key per user-approved payment. Reuse it only when retrying that payment."

var mcpTools = func() []mcpTool {
	str := object{"type": "string", "minLength": 1}
	price := object{"type": "number", "exclusiveMinimum": 0, "multipleOf": 0.00000001}
	return []mcpTool{
		tool("srn_fetch", "GET an srn:// page as Markdown or text. Reports authenticated identity and the content signature on the original response.", object{"url": str}, "url"),
		tool("srn_search", "Search SRN pages using the local index or search.site. Returns at most 10 hits.", object{"query": str, "limit": object{"type": "integer", "minimum": 1, "maximum": 10}}, "query"),
		tool("srn_ask", "Only call when the user explicitly asked for it in this conversation. Confirm the target and price with the user. Requires -allow-ask. Pay one agent for an answer to this exact question. target is a root ID or SRN name. max_price_coins bounds both deposits and miner fees."+paymentKeyHelp, object{"target": str, "question": object{"type": "string", "minLength": 1, "maxLength": 500}, "max_price_coins": price, "idempotency_key": str}, "target", "question", "idempotency_key"),
		tool("srn_openings", "List recorded channel openings and current refund eligibility. Pass the returned next cursor as after for another page.", object{"after": str}),
		tool("srn_refund", "Confirm the opening transaction ID and miner fee with the user before recovering an expired channel. refund_max_fee is in base units and defaults to four times the current base fee times signed size plus tip.", object{"open_txid": str, "refund_max_fee": object{"type": "integer", "minimum": 1}}, "open_txid"),
		tool("srn_balance", "Read the configured wallet address and testnet LTX balance in coins and base units.", object{}),
		tool("srn_send", "Only call when the user explicitly asked for it in this conversation. Confirm the target and price with the user. Transfer testnet LTX to a 64-hex wallet address. Requires -allow-send. Confirm the destination and amount with the user."+paymentKeyHelp, object{"to": str, "amount_coins": price, "idempotency_key": str}, "to", "amount_coins", "idempotency_key"),
		tool("srn_resolve", "Resolve an SRN name to its server ID and report verification against the pinned chain node.", object{"name": str}, "name"),
	}
}()

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func protocolError(id json.RawMessage, code int, message string) object {
	return object{"jsonrpc": "2.0", "id": id, "error": object{"code": code, "message": message}}
}

// The reader owns the handshake and request IDs. A bounded FIFO worker owns
// the wallet, budget and idempotency cache. Pings never wait for that worker.
type mcpJob struct {
	ctx       context.Context
	id        json.RawMessage
	key, name string
	args      map[string]json.RawMessage
}

// Cancellation and the first reservation share a lock. Once signing starts,
// finish the exchange and retain its outcome for an idempotent retry.
type toolContext struct {
	context.Context
	stop    context.CancelFunc
	mu      sync.Mutex
	signing bool
}

func (c *toolContext) cancelWait() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.signing {
		c.stop()
	}
}

func toolReply(id json.RawMessage, text string, failed bool) object {
	return object{"jsonrpc": "2.0", "id": id, "result": object{"content": []object{{"type": "text", "text": text}}, "isError": failed}}
}

func toolFailure(id json.RawMessage, d *diagnostic) object {
	reply := toolReply(id, d.Error(), true)
	reply["result"].(object)["structuredContent"] = d
	return reply
}

func requestKey(id json.RawMessage) (string, bool) {
	if len(id) > 0 && id[0] == '"' {
		var str string
		if json.Unmarshal(id, &str) == nil {
			return "s" + str, true
		}
	}
	n, err := strconv.ParseInt(string(id), 10, 64)
	return "i" + strconv.FormatInt(n, 10), err == nil
}

func (s *mcpServer) serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<20)
	enc := json.NewEncoder(out)
	var output sync.Mutex
	var writeErr error
	var active sync.Map
	var disconnected atomic.Bool
	disconnect := func() {
		disconnected.Store(true)
		active.Range(func(_, v any) bool { v.(*toolContext).cancelWait(); return true })
	}
	write := func(reply object) {
		output.Lock()
		defer output.Unlock()
		if writeErr == nil {
			writeErr = enc.Encode(reply)
			if writeErr != nil {
				disconnect()
			}
		}
	}
	cancel := func(key string) {
		if c, ok := active.Load(key); ok {
			c.(*toolContext).cancelWait()
		}
	}
	// An unrelated payment must never run just because a timed-out client
	// left it in the FIFO. Same-key callers replay through the serial worker.
	var payments sync.Mutex
	var inflightKey string
	var pending int
	isPaid := func(name string) bool { return name == "srn_ask" || name == "srn_send" || name == "srn_refund" }
	jobs := make(chan mcpJob, 32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for j := range jobs {
			text, err := s.call(j.ctx, j.name, j.args)
			reply := toolReply(j.id, text, false)
			if err != nil {
				reply = toolFailure(j.id, localDiagnostic(err))
			}
			if isPaid(j.name) {
				payments.Lock()
				pending--
				payments.Unlock()
			}
			write(reply)
			j.ctx.(*toolContext).stop()
			active.Delete(j.key)
		}
	}()
	submit := func(j mcpJob) bool {
		if isPaid(j.name) {
			k, _ := textArg(j.args, "idempotency_key", 128)
			payments.Lock()
			defer payments.Unlock()
			if pending > 0 && (k == "" || inflightKey != k) {
				write(toolFailure(j.id, errBusy))
				return true
			}
			inflightKey = k
		}
		ctx, stop := context.WithCancel(context.Background())
		j.ctx = &toolContext{Context: ctx, stop: stop}
		active.Store(j.key, j.ctx)
		if disconnected.Load() {
			stop()
		}
		select {
		case jobs <- j:
			if isPaid(j.name) {
				pending++
			}
			return true
		default:
			active.Delete(j.key)
			stop()
			return false
		}
	}
	var readErr error
	for {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			write(protocolError(nil, -32600, "request exceeds 1 MiB"))
		} else if len(line) > 0 {
			if reply := s.dispatch(bytes.TrimSpace(line), submit, cancel); reply != nil {
				write(reply)
			}
		}
		if err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
	}
	disconnect()
	close(jobs)
	<-done
	return errors.Join(readErr, writeErr)
}

func (s *mcpServer) dispatch(line []byte, submit func(mcpJob) bool, cancel func(string)) object {
	if !utf8.Valid(line) || !json.Valid(line) {
		return protocolError(nil, -32700, "parse error")
	}
	var req mcpRequest
	if json.Unmarshal(line, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" {
		return protocolError(nil, -32600, "invalid request")
	}
	if len(req.ID) == 0 {
		switch req.Method {
		case "notifications/cancelled":
			var p struct{ RequestID json.RawMessage }
			if json.Unmarshal(req.Params, &p) == nil {
				if key, ok := requestKey(p.RequestID); ok {
					cancel(key)
				}
			}
		}
		return nil
	}
	key, ok := requestKey(req.ID)
	if !ok {
		return protocolError(nil, -32600, "invalid request id")
	}
	if s.ids == nil {
		s.ids = make(map[[32]byte]bool)
	}
	digest := sha256.Sum256([]byte(key))
	if s.ids[digest] {
		return protocolError(req.ID, -32600, "reused request id")
	}
	if len(s.ids) >= 65536 {
		return protocolError(req.ID, -32000, "session request limit reached")
	}
	s.ids[digest] = true
	if len(req.Params) > 0 && req.Params[0] != '{' {
		return protocolError(req.ID, -32602, "params must be an object")
	}
	var result any
	switch req.Method {
	case "initialize":
		var p struct{ ProtocolVersion string }
		if s.initialized || json.Unmarshal(req.Params, &p) != nil || p.ProtocolVersion == "" {
			return protocolError(req.ID, -32602, "invalid initialization")
		}
		version := "2025-06-18"
		if p.ProtocolVersion == "2024-11-05" {
			version = p.ProtocolVersion
		}
		result = object{"protocolVersion": version, "serverInfo": object{"name": "srn", "version": "1"}, "capabilities": object{"tools": object{}}}
		s.initialized = true
	case "ping":
		result = object{}
	case "tools/list", "tools/call":
		if req.Method == "tools/list" {
			result = object{"tools": mcpTools}
			break
		}
		var p struct {
			Name      string
			Arguments json.RawMessage
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Name == "" {
			return protocolError(req.ID, -32602, "expected tool name and arguments")
		}
		var spec *mcpTool
		for i := range mcpTools {
			if mcpTools[i].Name == p.Name {
				spec = &mcpTools[i]
				break
			}
		}
		if spec == nil {
			return protocolError(req.ID, -32602, "unknown tool")
		}
		var args map[string]json.RawMessage
		var err error
		if len(p.Arguments) > 0 && (json.Unmarshal(p.Arguments, &args) != nil || args == nil) {
			err = problem("invalid_request", "arguments must be an object")
		}
		for k, v := range args {
			if _, ok := spec.Schema["properties"].(object)[k]; !ok || bytes.Equal(v, []byte("null")) {
				err = problem("invalid_request", "unexpected or null argument")
				break
			}
		}
		if err != nil {
			return toolFailure(req.ID, localDiagnostic(err))
		}
		required, _ := spec.Schema["required"].([]string)
		for _, field := range required {
			if _, ok := args[field]; !ok {
				return toolFailure(req.ID, problem("missing_argument", fmt.Sprintf("missing %s", field)))
			}
		}
		if !submit(mcpJob{id: req.ID, key: key, name: p.Name, args: args}) {
			return protocolError(req.ID, -32000, "tool queue is full")
		}
		return nil
	default:
		return protocolError(req.ID, -32601, "method not found")
	}
	return object{"jsonrpc": "2.0", "id": req.ID, "result": result}
}
