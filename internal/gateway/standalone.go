package gateway

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/sunboyzoey/GPT-BPS/internal/auth"
	"github.com/sunboyzoey/GPT-BPS/internal/proxy"
)

// StandaloneHandler adapts the account-slot scheduler to the public loopback
// Responses endpoint. Each request supplies its own complete history.
type StandaloneHandler struct {
	bridge    *proxy.Server
	store     proxy.CredentialSource
	fallback  http.Handler
	key       string
	admission *admission
	bodies    requestBodyBudget
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closing   bool
	handlers  sync.WaitGroup
}

func NewStandaloneHandler(bridge *proxy.Server, store proxy.CredentialSource, key string, limits Limits) (*StandaloneHandler, error) {
	return NewStandaloneHandlerWithContext(context.Background(), bridge, store, key, limits)
}

// NewStandaloneHandlerWithContext drains admission as soon as the shared
// service context is canceled, even while HTTP cancellation reaches each request.
func NewStandaloneHandlerWithContext(serviceContext context.Context, bridge *proxy.Server, store proxy.CredentialSource, key string, limits Limits) (*StandaloneHandler, error) {
	if bridge == nil || store == nil || len(key) < 32 {
		return nil, errors.New("standalone bridge, credentials and persistent task key are required")
	}
	if limits.PerAccount > 10000 {
		return nil, errors.New("standalone max concurrency must be between 1 and 10000")
	}
	gate, err := newAdmission(limits)
	if err != nil {
		return nil, err
	}
	gate.serviceContext = serviceContext
	ctx, cancel := context.WithCancel(serviceContext)
	return &StandaloneHandler{bridge: bridge, store: store, fallback: bridge.Handler(), key: key, admission: gate, ctx: ctx, cancel: cancel}, nil
}

// Close stops admission and cancels active work; Wait must complete before the
// owner releases its state lock so another process cannot reuse a live slot.
func (s *StandaloneHandler) Close() {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.admission.close()
	s.bridge.CloseStartRate()
	s.cancel()
}

func (s *StandaloneHandler) Wait() { s.handlers.Wait() }

func (s *StandaloneHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	receivedAt := time.Now()
	s.mu.Lock()
	if s.closing || s.admission.serviceContext.Err() != nil {
		s.mu.Unlock()
		fail(w, http.StatusServiceUnavailable, "bps_gateway_draining")
		return
	}
	s.handlers.Add(1)
	s.mu.Unlock()
	defer s.handlers.Done()

	if r.Method != http.MethodPost || (r.URL.Path != "/v1/responses" && r.URL.Path != "/responses") {
		s.fallback.ServeHTTP(w, r)
		return
	}
	// Snapshot once: a credential file replaced while this request waits must
	// not change the account behind an already selected slot and task.
	token, account, err := s.store.Credentials()
	if err != nil || token == "" {
		fail(w, http.StatusUnauthorized, "basispoints_auth_unavailable")
		return
	}
	admissionKey := auth.AdmissionKeyFromToken(token)
	if fromToken := auth.AccountIDFromToken(token); fromToken != "" {
		account = fromToken
	}
	if account == "" {
		fail(w, http.StatusUnauthorized, "basispoints_account_id_missing")
		return
	}
	if admissionKey == "" {
		admissionKey = auth.AdmissionKey(account, "")
	}
	// Client session_id is neither an upstream task selector nor a trusted
	// history boundary. Each request carries its own full context.
	ctx, cancel := context.WithCancel(proxy.WithLogicalSession(r.Context(), ""))
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()
	startDeadline := receivedAt.Add(s.admission.limits.Wait)
	admissionCtx, stopAdmission := context.WithDeadline(ctx, startDeadline)
	defer stopAdmission()
	if err := s.admission.checkCapacity(admissionKey); err != nil {
		closeUnreadBody(w, r)
		s.failAdmission(w, ctx, err)
		return
	}
	// For HTTP/1.1, reaching EOF lets net/http watch for a disconnect during
	// admission. Uploads use a separate budget so slow clients own no slot.
	body := requestBuffer{budget: &s.bodies}
	defer body.release()
	if err := body.read(admissionCtx, w, r); err != nil {
		closeUnreadBody(w, r)
		s.failBodyRead(w, err)
		return
	}
	slot, release, err := s.admission.acquireSlot(admissionCtx, admissionKey, "")
	stopAdmission()
	if err != nil {
		s.failAdmission(w, ctx, err)
		return
	}
	defer release()
	turn, err := newSlotTurnID()
	if err != nil {
		fail(w, http.StatusInternalServerError, "bps_task_identity_unavailable")
		return
	}
	ctx = proxy.WithUpstreamTask(ctx, slotTaskID(s.key, admissionKey, slot), turn)
	w.Header().Set("X-BPS-Task-Slot", strconv.Itoa(slot))
	w.Header().Set("X-BPS-Queue-Ms", strconv.FormatInt(time.Since(receivedAt).Milliseconds(), 10))
	bridge := s.bridge.WithStartAuthorization("standalone", 0).
		WithStartDeadline(startDeadline).WithIsolatedReplay()
	request := r.WithContext(ctx)
	request.Body = proxy.NewBufferedResponsesBody(body.data, body.release)
	bridge.WithCredentials(fixed{token: token, account: account}).ServeHTTP(w, request)
}

func (s *StandaloneHandler) failAdmission(w http.ResponseWriter, ctx context.Context, err error) {
	switch {
	case errors.Is(err, errDraining) || s.ctx.Err() != nil || s.admission.serviceContext.Err() != nil:
		fail(w, http.StatusServiceUnavailable, "bps_gateway_draining")
	case errors.Is(err, errQueueFull):
		w.Header().Set("Retry-After", "1")
		fail(w, http.StatusTooManyRequests, "bps_queue_full")
	case ctx.Err() != nil:
		fail(w, 499, "request_cancelled")
	default:
		w.Header().Set("Retry-After", "1")
		fail(w, http.StatusTooManyRequests, "bps_queue_timeout")
	}
}
