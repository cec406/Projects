// Package ingest provides bounded TCP stream and UDP datagram CoT inputs.
package ingest

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
)

type TCPServer struct {
	address      string
	maxBytes     int
	idleTimeout  time.Duration
	frameTimeout time.Duration
	closing      bool
	processor    *gateway.Processor
	sem          chan struct{}
	mu           sync.Mutex
	listener     net.Listener
	connections  map[net.Conn]struct{}
	done         chan struct{}
	wg           sync.WaitGroup
}

func NewTCP(address string, maxBytes, maxConnections int, idleTimeout, frameTimeout time.Duration, processor *gateway.Processor) *TCPServer {
	return &TCPServer{address: address, maxBytes: maxBytes, idleTimeout: idleTimeout, frameTimeout: frameTimeout, processor: processor, sem: make(chan struct{}, maxConnections), connections: make(map[net.Conn]struct{}), done: make(chan struct{})}
}

func (s *TCPServer) Start(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.address)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = listener
	s.mu.Unlock()
	s.wg.Add(1)
	go s.acceptLoop(ctx)
	go func() { <-ctx.Done(); s.closeNetwork() }()
	return nil
}

func (s *TCPServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}
func (s *TCPServer) Done() <-chan struct{} { return s.done }

func (s *TCPServer) acceptLoop(ctx context.Context) {
	defer s.wg.Done()
	defer close(s.done)
	for {
		connection, err := s.listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, net.ErrClosed) {
				s.processor.TerminalFailure("tcp", err)
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Temporary() {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			s.processor.TerminalFailure("tcp", err)
			return
		}
		select {
		case s.sem <- struct{}{}:
			s.mu.Lock()
			if s.closing || ctx.Err() != nil {
				s.mu.Unlock()
				<-s.sem
				_ = connection.Close()
				continue
			}
			s.connections[connection] = struct{}{}
			s.wg.Add(1)
			s.mu.Unlock()
			go s.handle(connection)
		default:
			s.processor.RejectedConnection()
			_ = connection.Close()
		}
	}
}

func (s *TCPServer) handle(connection net.Conn) {
	defer s.wg.Done()
	defer func() { <-s.sem }()
	defer func() { s.mu.Lock(); delete(s.connections, connection); s.mu.Unlock(); _ = connection.Close() }()
	framer := NewFramer(s.maxBytes)
	buffer := make([]byte, 32*1024)
	var frameStart time.Time
	var readErr error
	for {
		for {
			if !frameStart.IsZero() && time.Since(frameStart) >= s.frameTimeout {
				if len(bytes.TrimSpace(framer.buffer)) > 0 {
					s.processor.Truncated()
				}
				return
			}
			frame, ready, err := framer.Next()
			if err != nil {
				s.processor.MalformedStream()
				return
			}
			if !ready {
				break
			}
			_, _ = s.processor.Handle(frame, "tcp", connection.RemoteAddr().String())
			frameStart = time.Time{}
			if framer.Buffered() > 0 {
				frameStart = time.Now()
			}
		}
		if readErr != nil {
			if framer.Buffered() > 0 && len(bytes.TrimSpace(framer.buffer)) > 0 {
				s.processor.Truncated()
			}
			return
		}
		deadline := time.Now().Add(s.idleTimeout)
		if !frameStart.IsZero() && frameStart.Add(s.frameTimeout).Before(deadline) {
			deadline = frameStart.Add(s.frameTimeout)
		}
		_ = connection.SetReadDeadline(deadline)
		n, err := connection.Read(buffer)
		if n > 0 {
			if frameStart.IsZero() {
				frameStart = time.Now()
			}
			framer.Push(buffer[:n])
		}
		readErr = err
	}
}

func (s *TCPServer) closeNetwork() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
	if s.listener != nil {
		_ = s.listener.Close()
	}
	for connection := range s.connections {
		_ = connection.Close()
	}
}

func (s *TCPServer) Wait() { s.wg.Wait() }
