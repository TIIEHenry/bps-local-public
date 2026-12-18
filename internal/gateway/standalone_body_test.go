package gateway

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/sunboyzoey/GPT-BPS/internal/proxy"
)

func standaloneBodyFixture(t *testing.T, limits Limits) (*StandaloneHandler, *httptest.Server) {
	t.Helper()
	store := fixed{token: "fixture", account: "fixture"}
	bridge, err := proxy.New(proxy.Config{Upstream: "http://127.0.0.1:1"}, store)
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewStandaloneHandler(bridge, store, strings.Repeat("x", 32), limits)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	t.Cleanup(func() {
		h.Close()
		h.Wait()
		server.Close()
	})
	return h, server
}

func standaloneBodyConn(t *testing.T, server *httptest.Server, framing, body string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /v1/responses HTTP/1.1\r\nHost: localhost\r\n%s\r\n\r\n%s", framing, body); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestStandaloneChunkedWaiterDisconnectReleasesQueue(t *testing.T) {
	h, server := standaloneBodyFixture(t, Limits{PerAccount: 1, Queue: 1, Wait: 5 * time.Second})
	release, err := h.admission.acquire(context.Background(), "fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	const body = `{"input":"hi"}`
	conn := standaloneBodyConn(t, server, "Transfer-Encoding: chunked", fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(body), body))
	waitQueued(t, h.admission, 1)
	_ = conn.Close()
	waitQueued(t, h.admission, 0)
	// A second request can take the one waiting place before any slot frees up.
	standaloneBodyConn(t, server, fmt.Sprintf("Content-Length: %d", len(body)), body)
	waitQueued(t, h.admission, 1)
}

func TestStandaloneRejectsUnfinishedUpload(t *testing.T) {
	for _, tc := range []struct {
		name, framing, code string
		status              int
		fillSlot            bool
	}{
		{"full queue", "Content-Length: 32", "bps_queue_full", http.StatusTooManyRequests, true},
		{"body limit", fmt.Sprintf("Content-Length: %d", proxy.MaxRequestBodyBytes+1), "bps_request_body_too_large", http.StatusRequestEntityTooLarge, false},
		{"upload deadline", "Content-Length: 32\r\nExpect: 100-continue", "bps_request_body_timeout", http.StatusRequestTimeout, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait := 5 * time.Second
			if tc.status == http.StatusRequestTimeout {
				wait = 200 * time.Millisecond
			}
			h, server := standaloneBodyFixture(t, Limits{PerAccount: 1, Queue: 0, Wait: wait})
			if tc.fillSlot {
				release, err := h.admission.acquire(context.Background(), "fixture", "")
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			conn := standaloneBodyConn(t, server, tc.framing, "{")
			reader := bufio.NewReader(conn)
			if tc.status == http.StatusRequestTimeout {
				res, err := http.ReadResponse(reader, nil)
				if err != nil || res.StatusCode != http.StatusContinue {
					t.Fatalf("expected upload to start, got %v, %v", res, err)
				}
				res.Body.Close()
				if snapshot := h.admission.snapshot(); snapshot["active"] != 0 || snapshot["queued"] != 0 {
					t.Fatalf("incomplete upload reserved generation capacity: %v", snapshot)
				}
			}
			res, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != tc.status || !strings.Contains(string(body), tc.code) {
				t.Fatalf("got HTTP %d %s with %v", res.StatusCode, body, err)
			}
		})
	}
}

func TestStandaloneUploadBudgetIncludesSliceGrowth(t *testing.T) {
	budget := requestBodyBudget{bytes: maxBufferedRequestBytes - 3*requestReadBufferBytes + 1}
	body := requestBuffer{budget: &budget}
	if _, err := body.Write(make([]byte, requestReadBufferBytes)); err != nil {
		t.Fatal(err)
	}
	if _, err := body.Write([]byte("x")); err != errRequestBufferFull {
		t.Fatalf("growth needed room for both slices, error = %v", err)
	}
	body.release()
	if budget.bytes != maxBufferedRequestBytes-3*requestReadBufferBytes+1 {
		t.Fatalf("body budget leaked: %d", budget.bytes)
	}
}

type cancelOnReadDeadline struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w cancelOnReadDeadline) SetReadDeadline(deadline time.Time) error {
	if !deadline.IsZero() && !deadline.After(time.Now()) {
		w.cancel()
	}
	return nil
}

func TestStandaloneRejectedBodyPreservesFailureAfterConnectionReadStops(t *testing.T) {
	for _, tc := range []struct {
		name, code    string
		status        int
		contentLength int64
		body          io.Reader
	}{
		{"queue full", "bps_queue_full", http.StatusTooManyRequests, 1, strings.NewReader("{")},
		{"buffer full", "bps_request_buffer_full", http.StatusServiceUnavailable, 1, strings.NewReader("{")},
		{"body limit", "bps_request_body_too_large", http.StatusRequestEntityTooLarge, proxy.MaxRequestBodyBytes + 1, strings.NewReader("{")},
		{"malformed body", "invalid_request_error", http.StatusBadRequest, -1, iotest.ErrReader(io.ErrUnexpectedEOF)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := standaloneBodyFixture(t, Limits{PerAccount: 1, Wait: 5 * time.Second})
			if tc.status == http.StatusTooManyRequests {
				release, err := h.admission.acquire(context.Background(), "fixture", "")
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			if tc.status == http.StatusServiceUnavailable {
				// Leave enough space for a scratch buffer, then fail the first
				// allocation while handing the complete body to the buffer.
				h.bodies.reserve(maxBufferedRequestBytes - requestReadBufferBytes)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := cancelOnReadDeadline{httptest.NewRecorder(), cancel}
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", tc.body)
			r.ContentLength = tc.contentLength
			h.ServeHTTP(w, r)
			if ctx.Err() != context.Canceled || w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("after connection read stopped, got HTTP %d %s with %v", w.Code, w.Body.String(), ctx.Err())
			}
		})
	}
}
