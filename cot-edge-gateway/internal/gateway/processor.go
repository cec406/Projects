// Package gateway connects transport-independent parsing, normalization, and storage.
package gateway

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"github.com/cec406/Projects/cot-edge-gateway/internal/model"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

// IngestStats are process-local atomics. Durable queue gauges come from Store.
type IngestStats struct {
	TCPEvents           uint64 `json:"tcp_events_total"`
	UDPEvents           uint64 `json:"udp_events_total"`
	InvalidTotal        uint64 `json:"invalid_total"`
	MalformedStreams    uint64 `json:"malformed_streams_total"`
	RejectedConnections uint64 `json:"rejected_connections_total"`
	TruncatedTotal      uint64 `json:"truncated_total"`
	StorageErrorsTotal  uint64 `json:"storage_errors_total"`
	TerminalError       string `json:"terminal_error,omitempty"`
}

type Processor struct {
	Parser              cot.Parser
	Store               *store.Store
	tcpEvents           atomic.Uint64
	udpEvents           atomic.Uint64
	invalid             atomic.Uint64
	malformed           atomic.Uint64
	rejectedConnections atomic.Uint64
	truncated           atomic.Uint64
	storageErrors       atomic.Uint64
	failureMu           sync.Mutex
	terminalError       string
}

func (p *Processor) Handle(data []byte, protocol, peer string) (store.EnqueueResult, error) {
	event, err := p.Parser.Parse(data)
	if err != nil {
		p.invalid.Add(1)
		return store.EnqueueResult{}, err
	}
	event.Source = model.Source{Protocol: protocol, Peer: peer}
	event.ReceivedAt = time.Now().UTC()
	event.State = "pending"
	if err := event.Normalize(); err != nil {
		p.invalid.Add(1)
		return store.EnqueueResult{}, fmt.Errorf("normalize event: %w", err)
	}
	result, err := p.Store.Enqueue(event)
	if err != nil {
		var conflict *store.ConflictError
		if !errors.Is(err, store.ErrQueueFull) && !errors.As(err, &conflict) {
			p.storageErrors.Add(1)
		}
		return store.EnqueueResult{}, err
	}
	if !result.Duplicate {
		switch protocol {
		case "tcp":
			p.tcpEvents.Add(1)
		case "udp":
			p.udpEvents.Add(1)
		}
	}
	return result, nil
}

func (p *Processor) MalformedStream()    { p.malformed.Add(1) }
func (p *Processor) RejectedConnection() { p.rejectedConnections.Add(1) }
func (p *Processor) Truncated()          { p.truncated.Add(1) }
func (p *Processor) TerminalFailure(component string, err error) {
	p.failureMu.Lock()
	defer p.failureMu.Unlock()
	if p.terminalError == "" {
		p.terminalError = fmt.Sprintf("%s: %v", component, err)
	}
}

func (p *Processor) Stats() IngestStats {
	p.failureMu.Lock()
	defer p.failureMu.Unlock()
	return IngestStats{
		TCPEvents: p.tcpEvents.Load(), UDPEvents: p.udpEvents.Load(), InvalidTotal: p.invalid.Load(),
		MalformedStreams: p.malformed.Load(), RejectedConnections: p.rejectedConnections.Load(),
		TruncatedTotal: p.truncated.Load(), StorageErrorsTotal: p.storageErrors.Load(), TerminalError: p.terminalError,
	}
}
