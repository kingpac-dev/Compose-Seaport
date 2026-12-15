package streammux

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/moby/moby/api/pkg/stdcopy"
)

// DemuxLogs decodes Docker's 8-byte multiplexed log stream (when Tty: false) via stdcopy.StdCopy
// or reads raw lines when Tty: true, redacts any registered secrets, and emits structured LogEvents.
func DemuxLogs(ctx context.Context, src io.Reader, hasTTY bool, redactor *security.SecretRedactor, emit func(rpc.LogEvent)) error {
	var seq atomic.Int64
	var emitMu sync.Mutex
	emitLine := func(streamName, line string) {
		if redactor != nil {
			line = redactor.Redact(line)
		}
		ev := rpc.LogEvent{
			SeqID:     seq.Add(1),
			Stream:    streamName,
			Line:      line,
			Timestamp: time.Now().UnixMilli(),
		}
		emitMu.Lock()
		emit(ev)
		emitMu.Unlock()
	}

	if hasTTY {
		sc := bufio.NewScanner(src)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
				emitLine("stdout", sc.Text())
			}
		}
		return sc.Err()
	}

	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	var wg sync.WaitGroup
	wg.Add(2)

	readPipe := func(streamName string, r io.ReadCloser) {
		defer wg.Done()
		defer r.Close()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			emitLine(streamName, sc.Text())
		}
	}
	go readPipe("stdout", outR)
	go readPipe("stderr", errR)

	_, copyErr := stdcopy.StdCopy(outW, errW, src)
	_ = outW.Close()
	_ = errW.Close()
	wg.Wait()
	return copyErr
}

// LogBroker stores a bounded ring buffer of recent LogEvents for SSE Last-Event-ID replay.
type LogBroker struct {
	mu       sync.RWMutex
	maxSize  int
	history  []rpc.LogEvent
	subs     map[chan rpc.LogEvent]struct{}
	nextSeq  int64
	redactor *security.SecretRedactor
}

func NewLogBroker(maxHistory int, redactor *security.SecretRedactor) *LogBroker {
	if maxHistory <= 0 {
		maxHistory = 1000
	}
	return &LogBroker{
		maxSize:  maxHistory,
		subs:     map[chan rpc.LogEvent]struct{}{},
		redactor: redactor,
	}
}

func (b *LogBroker) Publish(streamName, line string) rpc.LogEvent {
	if b.redactor != nil {
		line = b.redactor.Redact(line)
	}
	b.mu.Lock()
	b.nextSeq++
	ev := rpc.LogEvent{
		SeqID:     b.nextSeq,
		Stream:    streamName,
		Line:      line,
		Timestamp: time.Now().UnixMilli(),
	}
	b.history = append(b.history, ev)
	if len(b.history) > b.maxSize {
		b.history = b.history[len(b.history)-b.maxSize:]
	}
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.Unlock()
	return ev
}

// ServeSSE streams log events over HTTP/2 Server-Sent Events with Last-Event-ID catchup replay.
func (b *LogBroker) ServeSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	var lastID int64
	if raw := r.Header.Get("Last-Event-ID"); raw != "" {
		lastID, _ = strconv.ParseInt(raw, 10, 64)
	}

	ch := make(chan rpc.LogEvent, 256)
	b.mu.Lock()
	var replay []rpc.LogEvent
	for _, ev := range b.history {
		if ev.SeqID > lastID {
			replay = append(replay, ev)
		}
	}
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
		close(ch)
	}()

	writeEv := func(ev rpc.LogEvent) {
		payload, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", ev.SeqID, payload)
		flusher.Flush()
	}

	for _, ev := range replay {
		writeEv(ev)
	}
	if len(replay) == 0 {
		_, _ = fmt.Fprint(w, ": connected\n\n")
		flusher.Flush()
	}
	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev := <-ch:
			writeEv(ev)
		}
	}
}

// BridgeWebSocketPTY bridges a browser @xterm/xterm WebSocket with an interactive container PTY.
// Binary protocol: 0x00 + raw stdin/stdout, 0x01 + JSON {"cols": N, "rows": M}.
func BridgeWebSocketPTY(ctx context.Context, w http.ResponseWriter, r *http.Request, pty io.ReadWriteCloser, onResize func(cols, rows uint) error, originPatterns ...string) error {
	defer pty.Close()
	var opts *websocket.AcceptOptions
	if len(originPatterns) > 0 {
		opts = &websocket.AcceptOptions{OriginPatterns: originPatterns}
	}
	conn, err := websocket.Accept(w, r, opts)
	if err != nil {
		return err
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// PTY stdout -> WebSocket (0x00 + raw bytes)
	go func() {
		defer cancel()
		buf := make([]byte, 16*1024)
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				frame := make([]byte, 1+n)
				frame[0] = rpc.FrameData
				copy(frame[1:], buf[:n])
				if werr := conn.Write(ctx, websocket.MessageBinary, frame); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// WebSocket -> PTY stdin / resize
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return nil
		}
		if len(data) == 0 {
			continue
		}
		switch data[0] {
		case rpc.FrameData:
			if len(data) > 1 {
				if _, werr := pty.Write(data[1:]); werr != nil {
					return werr
				}
			}
		case rpc.FrameResize:
			var sz rpc.ResizePayload
			if len(data) > 1 && json.Unmarshal(data[1:], &sz) == nil && onResize != nil {
				_ = onResize(uint(sz.Cols), uint(sz.Rows))
			}
		}
	}
}
