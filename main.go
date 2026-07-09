package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// --- CONFIGURATION STRUCT ---
type Config struct {
	Port     int      `json:"port"`
	Backends []string `json:"backends"`
}

// --- CORE STRUCTS ---
type Backend struct {
	URL          *url.URL
	Alive        bool
	mux          sync.RWMutex
	ReverseProxy *httputil.ReverseProxy
}

func (b *Backend) SetAlive(alive bool) {
	b.mux.Lock()
	b.Alive = alive
	b.mux.Unlock()
}

func (b *Backend) IsAlive() bool {
	b.mux.RLock()
	alive := b.Alive
	b.mux.RUnlock()
	return alive
}

type ServerPool struct {
	backends []*Backend
	current  uint64
}

func (s *ServerPool) AddBackend(backend *Backend) {
	s.backends = append(s.backends, backend)
}

func (s *ServerPool) NextPeer() *Backend {
	next := atomic.AddUint64(&s.current, uint64(1))
	l := uint64(len(s.backends))

	for i := uint64(0); i < l; i++ {
		idx := next % l
		if s.backends[idx].IsAlive() {
			if i != 0 {
				atomic.StoreUint64(&s.current, next)
			}
			return s.backends[idx]
		}
		next++
	}
	return nil
}

func (s *ServerPool) lbHandler(w http.ResponseWriter, r *http.Request) {
	peer := s.NextPeer()
	if peer != nil {
		// Using slog for structured key-value logging
		slog.Info("routing traffic", "client_ip", r.RemoteAddr, "target", peer.URL.String())
		peer.ReverseProxy.ServeHTTP(w, r)
		return
	}
	http.Error(w, "Service not available", http.StatusServiceUnavailable)
}

func (s *ServerPool) healthCheck() {
	for _, b := range s.backends {
		status := "up"
		timeout := 2 * time.Second
		conn, err := net.DialTimeout("tcp", b.URL.Host, timeout)

		if err != nil {
			b.SetAlive(false)
			status = "down"
		} else {
			b.SetAlive(true)
			conn.Close()
		}
		slog.Debug("health check result", "server", b.URL.Host, "status", status)
	}
}

func (s *ServerPool) StartHealthCheck() {
	t := time.NewTicker(time.Second * 10)
	for {
		select {
		case <-t.C:
			s.healthCheck()
		}
	}
}

// --- MAIN LIFECYCLE ---
func main() {
	// 1. Initialize structured JSON logger
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	// 2. Load Configuration from JSON
	configFile, err := os.Open("config.json")
	if err != nil {
		slog.Error("failed to open config.json", "error", err)
		os.Exit(1)
	}
	defer configFile.Close()

	var config Config
	if err := json.NewDecoder(configFile).Decode(&config); err != nil {
		slog.Error("failed to parse config.json", "error", err)
		os.Exit(1)
	}

	// 3. Initialize Server Pool
	serverPool := ServerPool{}
	for _, port := range config.Backends {
		serverUrl, err := url.Parse(port)
		if err != nil {
			slog.Error("invalid backend URL", "url", port, "error", err)
			continue
		}
		proxy := httputil.NewSingleHostReverseProxy(serverUrl)
		serverPool.AddBackend(&Backend{
			URL:          serverUrl,
			Alive:        true,
			ReverseProxy: proxy,
		})
		slog.Info("configured backend", "url", serverUrl.String())
	}

	// 4. Start Health Checks
	go serverPool.StartHealthCheck()

	// 5. Configure the HTTP Server
	server := &http.Server{
		Addr:    fmt.Sprintf(":%d", config.Port),
		Handler: http.HandlerFunc(serverPool.lbHandler),
	}

	// 6. Run the server in a Goroutine so it doesn't block
	go func() {
		slog.Info("load balancer started", "port", config.Port)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server crashed", "error", err)
			os.Exit(1)
		}
	}()

	// 7. Graceful Shutdown Setup
	// Create a channel that listens for OS interrupt signals (Ctrl+C, Docker stop)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	// The main function blocks here until a signal is received in the channel
	<-quit
	slog.Info("shutting down server... waiting for active connections to finish")

	// Create a context with a 10-second timeout
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Tell the server to stop accepting new connections and finish active ones
	if err := server.Shutdown(ctx); err != nil {
		slog.Error("server forced to shutdown", "error", err)
	}

	slog.Info("server exited gracefully")
}