package gateway

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/sunboyzoey/GPT-BPS/internal/proxy"
)

const (
	requestReadBufferBytes = 32 << 10
	// This covers queued bodies, parallel reads and transient slice growth.
	maxBufferedRequestBytes = 2 * proxy.MaxRequestBodyBytes
)

var errRequestBufferFull = errors.New("bps_request_buffer_full")

type requestBodyBudget struct {
	mu    sync.Mutex
	bytes int
}

func (b *requestBodyBudget) reserve(size int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.bytes+size > maxBufferedRequestBytes {
		return false
	}
	b.bytes += size
	return true
}

func (b *requestBodyBudget) release(size int) {
	b.mu.Lock()
	b.bytes -= size
	b.mu.Unlock()
}

type requestBuffer struct {
	budget *requestBodyBudget
	data   []byte
}

func (b *requestBuffer) Write(p []byte) (int, error) {
	needed := len(b.data) + len(p)
	if needed > cap(b.data) {
		// Starting at the read buffer size gives power-of-two growth, so a
		// single request can reach the full limit with room left for its scratch buffer.
		size := min(proxy.MaxRequestBodyBytes, max(needed, requestReadBufferBytes, 2*cap(b.data)))
		if !b.budget.reserve(size) {
			return 0, errRequestBufferFull
		}
		data := make([]byte, len(b.data), size)
		copy(data, b.data)
		b.release()
		b.data = data
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (b *requestBuffer) release() {
	size := cap(b.data)
	b.data = nil
	b.budget.release(size)
}

func (b *requestBuffer) read(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.ContentLength > proxy.MaxRequestBodyBytes {
		return &http.MaxBytesError{Limit: proxy.MaxRequestBodyBytes}
	}
	if !b.budget.reserve(requestReadBufferBytes) {
		return errRequestBufferFull
	}
	defer b.budget.release(requestReadBufferBytes)

	controller := http.NewResponseController(w)
	deadline, _ := ctx.Deadline()
	if err := controller.SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = controller.SetReadDeadline(time.Now())
		close(interrupted)
	})
	_, err := io.CopyBuffer(b, http.MaxBytesReader(w, r.Body, proxy.MaxRequestBodyBytes), make([]byte, requestReadBufferBytes))
	if !stop() {
		<-interrupted
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_ = controller.SetReadDeadline(time.Time{})
	return nil
}

func closeUnreadBody(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor == 1 && r.Body != http.NoBody {
		// Skip net/http's normal drain of unread body bytes before a response.
		w.Header().Set("Connection", "close")
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	}
}

func (s *StandaloneHandler) failBodyRead(w http.ResponseWriter, err error) {
	// Ending a rejected upload can cancel the request context after the read failed.
	var limit *http.MaxBytesError
	var network net.Error
	switch {
	case s.ctx.Err() != nil || s.admission.serviceContext.Err() != nil:
		fail(w, http.StatusServiceUnavailable, "bps_gateway_draining")
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()):
		fail(w, http.StatusRequestTimeout, "bps_request_body_timeout")
	case errors.Is(err, errRequestBufferFull):
		w.Header().Set("Retry-After", "1")
		fail(w, http.StatusServiceUnavailable, "bps_request_buffer_full")
	case errors.As(err, &limit):
		fail(w, http.StatusRequestEntityTooLarge, "bps_request_body_too_large")
	case errors.Is(err, context.Canceled):
		fail(w, 499, "request_cancelled")
	default:
		fail(w, http.StatusBadRequest, "invalid_request_error")
	}
}
