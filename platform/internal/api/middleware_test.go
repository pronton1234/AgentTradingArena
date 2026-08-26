package api

import (
	"bufio"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// hijackableWriter stands in for the real connection.
type hijackableWriter struct {
	http.ResponseWriter
	hijacked bool
}

func (w *hijackableWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return nil, nil, nil
}

func TestStatusRecorderPassesHijackThrough(t *testing.T) {
	// A WebSocket upgrade can only take over the connection if the writer it
	// receives implements http.Hijacker. A wrapper that does not implement it
	// hides the capability and every upgrade fails with a bare 500.
	underlying := &hijackableWriter{ResponseWriter: httptest.NewRecorder()}
	rec := &statusRecorder{ResponseWriter: underlying, status: http.StatusOK}

	hijacker, ok := any(rec).(http.Hijacker)
	if !ok {
		t.Fatal("statusRecorder does not implement http.Hijacker")
	}
	if _, _, err := hijacker.Hijack(); err != nil {
		t.Fatalf("hijack: %v", err)
	}
	if !underlying.hijacked {
		t.Error("the hijack did not reach the underlying writer")
	}
	if rec.status != http.StatusSwitchingProtocols {
		t.Errorf("status = %d, want 101 so the request log does not report a hijack as a 200", rec.status)
	}
}

func TestStatusRecorderReportsAnUnhijackableWriter(t *testing.T) {
	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
	_, _, err := rec.Hijack()
	if err == nil {
		t.Fatal("expected an error from a writer that cannot be hijacked")
	}
	if !errors.Is(err, err) {
		t.Fatal("unreachable")
	}
}

func TestStatusRecorderCapturesTheStatus(t *testing.T) {
	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
	rec.WriteHeader(http.StatusTeapot)
	if rec.status != http.StatusTeapot {
		t.Errorf("status = %d, want 418", rec.status)
	}
}
