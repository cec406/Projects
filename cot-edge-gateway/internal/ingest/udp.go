package ingest

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
)

type UDPServer struct {
	address     string
	maxBytes    int
	readTimeout time.Duration
	processor   *gateway.Processor
	mu          sync.Mutex
	connection  *net.UDPConn
	done        chan struct{}
}

func NewUDP(address string, maxBytes int, readTimeout time.Duration, processor *gateway.Processor) *UDPServer {
	return &UDPServer{address: address, maxBytes: maxBytes, readTimeout: readTimeout, processor: processor, done: make(chan struct{})}
}

func (s *UDPServer) Start(ctx context.Context) error {
	address, err := net.ResolveUDPAddr("udp", s.address)
	if err != nil {
		return err
	}
	connection, err := net.ListenUDP("udp", address)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.connection = connection
	s.mu.Unlock()
	go func() { <-ctx.Done(); _ = connection.Close() }()
	go s.serve(ctx)
	return nil
}

func (s *UDPServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connection == nil {
		return ""
	}
	return s.connection.LocalAddr().String()
}
func (s *UDPServer) Done() <-chan struct{} { return s.done }

func (s *UDPServer) serve(ctx context.Context) {
	defer close(s.done)
	buffer := make([]byte, s.maxBytes+1)
	for {
		_ = s.connection.SetReadDeadline(time.Now().Add(s.readTimeout))
		n, peer, err := s.connection.ReadFromUDP(buffer)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, net.ErrClosed) {
				s.processor.TerminalFailure("udp", err)
				return
			}
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			s.processor.TerminalFailure("udp", err)
			return
		}
		if n > s.maxBytes {
			s.processor.Truncated()
			continue
		}
		frame := append([]byte(nil), buffer[:n]...)
		_, _ = s.processor.Handle(frame, "udp", peer.String())
	}
}
