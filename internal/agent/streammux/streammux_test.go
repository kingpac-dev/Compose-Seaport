package streammux_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/streammux"
	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

func buildStdFrame(stream byte, msg string) []byte {
	hdr := make([]byte, 8)
	hdr[0] = stream
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(msg)))
	return append(hdr, []byte(msg)...)
}

func TestDemuxLogs8ByteHeaderAndRedact(t *testing.T) {
	var buf bytes.Buffer
	buf.Write(buildStdFrame(1, "server ready token=my_secret_token_999\n"))
	buf.Write(buildStdFrame(2, "warning: cache miss\n"))

	redactor := security.NewSecretRedactor("my_secret_token_999")
	var events []rpc.LogEvent
	err := streammux.DemuxLogs(context.Background(), &buf, false, redactor, func(ev rpc.LogEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("DemuxLogs failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	var gotOut, gotErr bool
	for _, ev := range events {
		if strings.Contains(ev.Line, "my_secret_token_999") {
			t.Fatalf("secret leaked in log event: %s", ev.Line)
		}
		if ev.Stream == "stdout" && strings.Contains(ev.Line, "[REDACTED]") {
			gotOut = true
		}
		if ev.Stream == "stderr" && strings.Contains(ev.Line, "cache miss") {
			gotErr = true
		}
	}
	if !gotOut || !gotErr {
		t.Fatalf("expected both stdout and stderr events, got %+v", events)
	}
}

func TestLogBrokerSSEReplayWithLastEventID(t *testing.T) {
	broker := streammux.NewLogBroker(50, nil)
	broker.Publish("stdout", "line-1")
	broker.Publish("stdout", "line-2")
	broker.Publish("stderr", "line-3")

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/logs", nil).WithContext(ctx)
	req.Header.Set("Last-Event-ID", "1")
	rec := httptest.NewRecorder()
	broker.ServeSSE(rec, req)

	body := rec.Body.String()
	if strings.Contains(body, "line-1") {
		t.Fatalf("did not expect already-seen line-1 in SSE replay: %s", body)
	}
	if !strings.Contains(body, "line-2") || !strings.Contains(body, "line-3") {
		t.Fatalf("expected line-2 and line-3 in SSE replay, got:\n%s", body)
	}
}
