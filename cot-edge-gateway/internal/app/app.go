// Package app wires configuration, durable storage, inputs, APIs, and graceful shutdown.
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc"

	"github.com/cec406/Projects/cot-edge-gateway/internal/config"
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
	"github.com/cec406/Projects/cot-edge-gateway/internal/forwarder"
	"github.com/cec406/Projects/cot-edge-gateway/internal/gateway"
	cotedgev1 "github.com/cec406/Projects/cot-edge-gateway/internal/gen/cotedge/v1"
	"github.com/cec406/Projects/cot-edge-gateway/internal/grpcapi"
	"github.com/cec406/Projects/cot-edge-gateway/internal/httpapi"
	"github.com/cec406/Projects/cot-edge-gateway/internal/ingest"
	"github.com/cec406/Projects/cot-edge-gateway/internal/store"
)

type Addresses struct {
	HTTP string
	GRPC string
	TCP  string
	UDP  string
}

type App struct {
	cfg          config.Config
	store        *store.Store
	forwarder    *forwarder.Forwarder
	processor    *gateway.Processor
	httpServer   *http.Server
	httpLn       net.Listener
	grpcServer   *grpc.Server
	grpcLn       net.Listener
	tcpServer    *ingest.TCPServer
	udpServer    *ingest.UDPServer
	addrs        Addresses
	wg           sync.WaitGroup
	cancel       context.CancelFunc
	shutdownOnce sync.Once
	shutdownDone chan struct{}
	shutdownErr  error
}

func New(cfg config.Config) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "journal.jsonl"), cfg.QueueCapacity, cfg.RecentCapacity)
	if err != nil {
		return nil, err
	}
	fwd := forwarder.New(st, cfg.Upstream.URL, cfg.Upstream.Enabled, cfg.Upstream.Timeout.Value(), cfg.Upstream.InitialBackoff.Value(), cfg.Upstream.MaxBackoff.Value())
	maxBytes := cfg.TCP.MaxEventBytes
	if cfg.UDP.MaxEventBytes > maxBytes {
		maxBytes = cfg.UDP.MaxEventBytes
	}
	proc := &gateway.Processor{Parser: cot.Parser{MaxBytes: maxBytes}, Store: st}
	httpSrv, err := httpapi.New(st, fwd, proc)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	a := &App{
		cfg: cfg, store: st, forwarder: fwd, processor: proc, shutdownDone: make(chan struct{}),
		httpServer: &http.Server{
			Addr: cfg.HTTP.Listen, Handler: httpSrv.Handler(),
			ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout.Value(),
			ReadTimeout:       cfg.HTTP.ReadTimeout.Value(),
			WriteTimeout:      cfg.HTTP.WriteTimeout.Value(),
			IdleTimeout:       cfg.HTTP.IdleTimeout.Value(),
		},
	}
	a.httpLn, err = net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("listen http %s: %w", cfg.HTTP.Listen, err)
	}
	a.addrs.HTTP = a.httpLn.Addr().String()
	configuredHost, _, _ := net.SplitHostPort(cfg.HTTP.Listen)
	_, actualPort, _ := net.SplitHostPort(a.addrs.HTTP)
	httpSrv.SetAllowedHost(net.JoinHostPort(configuredHost, actualPort))
	if cfg.GRPC.Enabled {
		a.grpcLn, err = net.Listen("tcp", cfg.GRPC.Listen)
		if err != nil {
			a.closeListeners()
			_ = st.Close()
			return nil, fmt.Errorf("listen grpc %s: %w", cfg.GRPC.Listen, err)
		}
		a.addrs.GRPC = a.grpcLn.Addr().String()
		a.grpcServer = grpc.NewServer()
		cotedgev1.RegisterGatewayServer(a.grpcServer, grpcapi.New(st, fwd, proc))
	}
	if cfg.TCP.Enabled {
		a.tcpServer = ingest.NewTCP(cfg.TCP.Listen, cfg.TCP.MaxEventBytes, cfg.TCP.MaxConnections, cfg.TCP.IdleTimeout.Value(), cfg.TCP.FrameTimeout.Value(), proc)
	}
	if cfg.UDP.Enabled {
		a.udpServer = ingest.NewUDP(cfg.UDP.Listen, cfg.UDP.MaxEventBytes, cfg.UDP.ReadTimeout.Value(), proc)
	}
	return a, nil
}

func (a *App) Start(ctx context.Context) error {
	ctx, a.cancel = context.WithCancel(ctx)
	if a.tcpServer != nil {
		if err := a.tcpServer.Start(ctx); err != nil {
			a.cancel()
			a.closeListeners()
			_ = a.store.Close()
			return err
		}
		a.addrs.TCP = a.tcpServer.Addr()
	}
	if a.udpServer != nil {
		if err := a.udpServer.Start(ctx); err != nil {
			a.cancel()
			if a.tcpServer != nil {
				a.tcpServer.Wait()
			}
			a.closeListeners()
			_ = a.store.Close()
			return err
		}
		a.addrs.UDP = a.udpServer.Addr()
	}
	if a.cfg.Upstream.Enabled {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			if err := a.forwarder.Run(ctx); err != nil && ctx.Err() == nil {
				a.processor.TerminalFailure("forwarder", err)
			}
		}()
	}
	if a.grpcServer != nil {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			if err := a.grpcServer.Serve(a.grpcLn); err != nil && ctx.Err() == nil {
				a.processor.TerminalFailure("grpc", err)
			}
		}()
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		err := a.httpServer.Serve(a.httpLn)
		if err != nil && !errors.Is(err, http.ErrServerClosed) && ctx.Err() == nil {
			a.processor.TerminalFailure("http", err)
		}
	}()
	return nil
}

func (a *App) Addresses() Addresses { return a.addrs }
func (a *App) Store() *store.Store  { return a.store }

// Shutdown returns by ctx's deadline even if a disk operation or handler is
// stuck. Cleanup continues in the background; the store is closed only after
// all workers have stopped to avoid racing an in-flight write.
func (a *App) Shutdown(ctx context.Context) error {
	a.shutdownOnce.Do(func() {
		if a.cancel != nil {
			a.cancel()
		}
		go func() {
			defer close(a.shutdownDone)
			if a.grpcServer != nil {
				done := make(chan struct{})
				go func() { a.grpcServer.GracefulStop(); close(done) }()
				select {
				case <-done:
				case <-ctx.Done():
					a.grpcServer.Stop()
				}
			}
			err := a.httpServer.Shutdown(ctx)
			if err != nil {
				_ = a.httpServer.Close()
			}
			if a.tcpServer != nil {
				a.tcpServer.Wait()
			}
			if a.udpServer != nil {
				<-a.udpServer.Done()
			}
			a.wg.Wait()
			if closeErr := a.store.Close(); closeErr != nil && err == nil {
				err = closeErr
			}
			a.shutdownErr = err
		}()
	})
	select {
	case <-a.shutdownDone:
		return a.shutdownErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *App) closeListeners() {
	if a.httpLn != nil {
		_ = a.httpLn.Close()
	}
	if a.grpcLn != nil {
		_ = a.grpcLn.Close()
	}
}

// Run blocks until ctx is cancelled, then drains cleanly within shutdownTimeout.
func Run(ctx context.Context, cfg config.Config, shutdownTimeout time.Duration) error {
	a, err := New(cfg)
	if err != nil {
		return err
	}
	if err := a.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return a.Shutdown(shutdownCtx)
}
