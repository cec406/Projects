// Package forwarder provides at-least-once HTTP delivery from the durable queue.
package forwarder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/model"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

type Stats struct {
	Enabled             bool       `json:"enabled"`
	Running             bool       `json:"running"`
	State               string     `json:"state"`
	AttemptsTotal       uint64     `json:"attempts_total"`
	DeliveredTotal      uint64     `json:"delivered_total"`
	FailuresTotal       uint64     `json:"failures_total"`
	ConsecutiveFailures uint64     `json:"consecutive_failures"`
	LastError           string     `json:"last_error,omitempty"`
	LastAttemptAt       *time.Time `json:"last_attempt_at,omitempty"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	NextBackoff         string     `json:"next_backoff,omitempty"`
}

type Forwarder struct {
	store          *store.Store
	url            string
	enabled        bool
	timeout        time.Duration
	initialBackoff time.Duration
	maxBackoff     time.Duration
	client         *http.Client
	drain          chan struct{}
	mu             sync.RWMutex
	stats          Stats
}

func New(s *store.Store, url string, enabled bool, timeout, initialBackoff, maxBackoff time.Duration) *Forwarder {
	return &Forwarder{
		store: s, url: url, enabled: enabled, timeout: timeout, initialBackoff: initialBackoff, maxBackoff: maxBackoff,
		client: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, drain: make(chan struct{}, 1),
		stats: Stats{Enabled: enabled, State: "disabled"},
	}
}

// Run exits cleanly on context cancellation. Pending events remain durable.
func (f *Forwarder) Run(ctx context.Context) error {
	if !f.enabled {
		return nil
	}
	f.setRunning(true)
	defer f.setRunning(false)
	backoff := f.initialBackoff
	for {
		event, err := f.store.Peek()
		if errors.Is(err, store.ErrNotFound) {
			f.update(func(s *Stats) { s.State = "idle"; s.NextBackoff = "" })
			select {
			case <-ctx.Done():
				return nil
			case <-f.store.Notifications():
				continue
			case <-f.drain:
				continue
			}
		}
		if err != nil {
			return err
		}
		f.update(func(s *Stats) { s.State = "delivering" })
		err = f.deliver(ctx, event)
		if err == nil {
			err = f.store.Ack(event.ID)
		}
		now := time.Now().UTC()
		f.update(func(s *Stats) {
			s.AttemptsTotal++
			s.LastAttemptAt = &now
			if err == nil {
				s.DeliveredTotal++
				s.ConsecutiveFailures = 0
				s.LastError = ""
				s.LastSuccessAt = &now
				s.NextBackoff = ""
			} else {
				s.FailuresTotal++
				s.ConsecutiveFailures++
				s.LastError = err.Error()
				s.NextBackoff = backoff.String()
			}
		})
		if err == nil {
			backoff = f.initialBackoff
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		f.update(func(s *Stats) { s.State = "backoff" })
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil
		case <-f.drain: // operator requested an immediate retry
			if !timer.Stop() {
				<-timer.C
			}
		case <-timer.C:
		}
		backoff *= 2
		if backoff > f.maxBackoff {
			backoff = f.maxBackoff
		}
	}
}

func (f *Forwarder) deliver(ctx context.Context, event model.Event) error {
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	requestCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, f.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "cot-edge-gateway-synthetic/1")
	// A cooperative upstream may use this key, but the gateway does not assume
	// idempotency and therefore makes no exactly-once claim.
	req.Header.Set("Idempotency-Key", event.ID)
	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("POST upstream: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upstream returned %s", resp.Status)
	}
	return nil
}

// Drain wakes an idle or backing-off forwarder. It never discards queue data.
func (f *Forwarder) Drain() {
	select {
	case f.drain <- struct{}{}:
	default:
	}
	f.store.Notify()
}

func (f *Forwarder) setRunning(value bool) {
	f.update(func(s *Stats) {
		s.Running = value
		if !value {
			s.State = "stopped"
		}
	})
}

func (f *Forwarder) update(update func(*Stats)) {
	f.mu.Lock()
	update(&f.stats)
	f.mu.Unlock()
}

func (f *Forwarder) Stats() Stats {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.stats
}
