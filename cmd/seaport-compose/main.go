package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      string    `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type callParams struct {
	Options       DeployOptions `json:"options"`
	RemoveVolumes bool          `json:"remove_volumes"`
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	reader := bufio.NewReaderSize(os.Stdin, 2<<20)
	var writeMu sync.Mutex

	writeJSON := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		b = append(b, '\n')
		writeMu.Lock()
		_, _ = os.Stdout.Write(b)
		writeMu.Unlock()
	}

	emitLog := func(line string) {
		writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"method":  "log",
			"params":  map[string]string{"line": line},
		})
	}

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var req rpcRequest
			if jerr := json.Unmarshal(line, &req); jerr != nil {
				writeJSON(rpcResponse{
					JSONRPC: "2.0",
					ID:      "",
					Error:   &rpcError{Code: -32700, Message: fmt.Sprintf("invalid json: %v", jerr)},
				})
			} else {
				var p callParams
				if len(req.Params) > 0 {
					_ = json.Unmarshal(req.Params, &p)
				}
				res, callErr := dispatch(ctx, req.Method, p, emitLog)
				if callErr != nil {
					writeJSON(rpcResponse{
						JSONRPC: "2.0",
						ID:      req.ID,
						Error:   &rpcError{Code: -32000, Message: callErr.Error()},
					})
				} else {
					writeJSON(rpcResponse{
						JSONRPC: "2.0",
						ID:      req.ID,
						Result:  res,
					})
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return
			}
			return
		}
	}
}

func dispatch(ctx context.Context, method string, p callParams, logSink func(string)) (any, error) {
	switch method {
	case "config_resolved":
		return ConfigResolved(ctx, p.Options)
	case "up":
		return map[string]string{"status": "ok"}, ComposeUp(ctx, p.Options, logSink)
	case "down":
		return map[string]string{"status": "ok"}, ComposeDown(ctx, p.Options, p.RemoveVolumes)
	case "ps":
		return ComposePs(ctx, p.Options)
	case "pull":
		return map[string]string{"status": "ok"}, ComposePull(ctx, p.Options, logSink)
	case "restart":
		return map[string]string{"status": "ok"}, ComposeRestart(ctx, p.Options, logSink)
	default:
		return nil, fmt.Errorf("unknown method %q", method)
	}
}
