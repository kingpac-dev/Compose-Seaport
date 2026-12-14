package rpc

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Stream binary frame types for PTY / multiplexed channels.
const (
	FrameData   byte = 0x00
	FrameResize byte = 0x01
)

// ResizePayload is encoded as JSON after FrameResize (0x01).
type ResizePayload struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// LogEvent represents a demultiplexed container or deploy log line delivered via SSE.
type LogEvent struct {
	SeqID     int64  `json:"seq_id"`
	Stream    string `json:"stream"` // stdout, stderr, system
	Line      string `json:"line"`
	Timestamp int64  `json:"timestamp"`
}

// Request represents a JSON-RPC 2.0 request or notification.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response represents a JSON-RPC 2.0 response.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError holds structured JSON-RPC error info.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("rpc error (%d): %s", e.Code, e.Message)
}

// WriteLine marshals v as a single newline-delimited JSON frame safely under a mutex.
func WriteLine(mu *sync.Mutex, w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal rpc message: %w", err)
	}
	b = append(b, '\n')
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("write rpc message: %w", err)
	}
	return nil
}

// ReadLine reads one newline-delimited JSON line up to 16 MiB.
func ReadLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	return line, nil
}

// WriteBinaryFrame writes a length-prefixed binary stream frame: [1B kind][4B uint32 BE len][payload].
func WriteBinaryFrame(mu *sync.Mutex, w io.Writer, kind byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = kind
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	if _, err := w.Write(hdr[:]); err != nil {
		return fmt.Errorf("write frame header: %w", err)
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return fmt.Errorf("write frame payload: %w", err)
		}
	}
	return nil
}

// ReadBinaryFrame reads a length-prefixed binary stream frame (max 8 MiB).
func ReadBinaryFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	kind := hdr[0]
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > 8<<20 {
		return 0, nil, fmt.Errorf("frame payload too large: %d bytes", n)
	}
	buf := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(r, buf); err != nil {
			return 0, nil, err
		}
	}
	return kind, buf, nil
}
