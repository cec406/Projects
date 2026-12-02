package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cec406/Projects/cot-edge-gateway/internal/app"
	"github.com/cec406/Projects/cot-edge-gateway/internal/config"
	"github.com/cec406/Projects/cot-edge-gateway/internal/cot"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(os.Args[2:])
	case "send-pli":
		err = runSendPLI(os.Args[2:])
	case "mock-upstream":
		err = runMockUpstream(os.Args[2:])
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		printUsage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `cot-gateway — synthetic CoT edge integration lab

Usage:
  cot-gateway serve [flags]
  cot-gateway send-pli [flags]
  cot-gateway mock-upstream [flags]
`)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to JSON config file")
	dataDir := fs.String("data-dir", "", "Override journal data directory")
	httpListen := fs.String("http", "", "Override HTTP listen address")
	grpcListen := fs.String("grpc", "", "Override gRPC listen address")
	tcpListen := fs.String("tcp", "", "Override CoT TCP listen address")
	udpListen := fs.String("udp", "", "Override CoT UDP listen address")
	enableUDP := fs.Bool("enable-udp", false, "Enable UDP CoT listener")
	upstreamURL := fs.String("upstream", "", "Override HTTP JSON upstream URL")
	disableUpstream := fs.Bool("disable-upstream", false, "Run without upstream forwarding")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg := config.Default()
	if *configPath != "" {
		var err error
		cfg, err = config.Load(*configPath)
		if err != nil {
			return err
		}
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}
	if *httpListen != "" {
		cfg.HTTP.Listen = *httpListen
	}
	if *grpcListen != "" {
		cfg.GRPC.Listen = *grpcListen
	}
	if *tcpListen != "" {
		cfg.TCP.Listen = *tcpListen
	}
	if *udpListen != "" {
		cfg.UDP.Listen = *udpListen
		cfg.UDP.Enabled = true
	}
	if *enableUDP {
		cfg.UDP.Enabled = true
	}
	if *upstreamURL != "" {
		cfg.Upstream.URL = *upstreamURL
		cfg.Upstream.Enabled = true
	}
	if *disableUpstream {
		cfg.Upstream.Enabled = false
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a, err := app.New(cfg)
	if err != nil {
		return err
	}
	if err := a.Start(ctx); err != nil {
		return err
	}
	addrs := a.Addresses()
	fmt.Printf("CoT Edge Gateway (SYNTHETIC LAB) listening: http=http://%s grpc=%s tcp=%s udp=%s upstream=%v\n",
		addrs.HTTP, addrs.GRPC, addrs.TCP, addrs.UDP, cfg.Upstream.Enabled)
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return a.Shutdown(shutdownCtx)
}

func runSendPLI(args []string) error {
	fs := flag.NewFlagSet("send-pli", flag.ContinueOnError)
	target := fs.String("target", "127.0.0.1:10000", "Gateway TCP or UDP address")
	protocol := fs.String("proto", "tcp", "Transport protocol: tcp or udp")
	uid := fs.String("uid", "SYNTH-PLI-ALPHA-01", "Synthetic CoT UID")
	lat := fs.Float64("lat", 37.7749, "Synthetic WGS84 latitude")
	lon := fs.Float64("lon", -122.4194, "Synthetic WGS84 longitude")
	hae := fs.Float64("hae", 18.5, "Synthetic height above ellipsoid (m)")
	count := fs.Int("count", 1, "Number of synthetic heartbeat events to send")
	interval := fs.Duration("interval", 250*time.Millisecond, "Interval between events when count > 1")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *count < 1 || *count > 10000 {
		return fmt.Errorf("count must be within [1,10000]")
	}
	if *protocol != "tcp" && *protocol != "udp" {
		return fmt.Errorf("proto must be tcp or udp")
	}

	conn, err := net.DialTimeout(*protocol, *target, 3*time.Second)
	if err != nil {
		return fmt.Errorf("dial %s %s: %w", *protocol, *target, err)
	}
	defer conn.Close()

	for i := 0; i < *count; i++ {
		now := time.Now().UTC()
		event := cot.SyntheticEvent(*uid, *lat+float64(i)*0.0001, *lon, *hae, now)
		if err := event.Normalize(); err != nil {
			return fmt.Errorf("invalid synthetic event: %w", err)
		}
		xmlPayload := fmt.Sprintf(
			`<event version="2.0" uid="%s" type="%s" time="%s" start="%s" stale="%s" how="m-g"><point lat="%.6f" lon="%.6f" hae="%.2f" ce="10.0" le="10.0"/><detail><remarks>SYNTHETIC PLI HEARTBEAT</remarks></detail></event>`,
			event.UID, event.Type,
			event.Time.Format(time.RFC3339Nano), event.Start.Format(time.RFC3339Nano), event.Stale.Format(time.RFC3339Nano),
			event.Latitude, event.Longitude, event.HAE,
		)
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if _, err := conn.Write([]byte(xmlPayload)); err != nil {
			return fmt.Errorf("write event %d: %w", i+1, err)
		}
		if i+1 < *count {
			time.Sleep(*interval)
		}
	}
	fmt.Printf("sent %d synthetic CoT PLI event(s) over %s to %s\n", *count, *protocol, *target)
	return nil
}

func runMockUpstream(args []string) error {
	fs := flag.NewFlagSet("mock-upstream", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:9091", "Loopback listen address")
	failStatus := fs.Int("fail-status", 0, "Return this HTTP status instead of 202 (for outage tests)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var mu sync.Mutex
	var events []json.RawMessage
	var total atomic.Uint64
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/events", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}
		if *failStatus >= 400 {
			http.Error(w, "simulated upstream outage", *failStatus)
			return
		}
		if !json.Valid(body) {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		mu.Lock()
		if len(events) >= 1000 {
			events = events[1:]
		}
		events = append(events, append(json.RawMessage(nil), body...))
		mu.Unlock()
		n := total.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "received_total": n})
	})
	mux.HandleFunc("GET /v1/received", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		out := append([]json.RawMessage(nil), events...)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"received_total": total.Load(), "retained": len(out), "events": out})
	})

	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	fmt.Printf("Synthetic mock upstream listening on http://%s\n", *listen)
	err := srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
