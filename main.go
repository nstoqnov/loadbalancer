package main

import (
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// Backend represents a single target server instance
type Backend struct {
	URL          *url.URL
	Alive        bool
	mux          sync.RWMutex // Protects the 'Alive' boolean from race conditions
	ReverseProxy *httputil.ReverseProxy
}

// SetAlive safely updates the backend's status
func (b *Backend) SetAlive(alive bool) {
	b.mux.Lock()
	b.Alive = alive
	b.mux.Unlock()
}

// IsAlive safely reads the backend's status
func (b *Backend) IsAlive() bool {
	b.mux.RLock()
	alive := b.Alive
	b.mux.RUnlock()
	return alive
}

// ServerPool holds our collection of backends
type ServerPool struct {
	backends []*Backend
	current  uint64 // Keeps track of whose turn it is
}

// AddBackend appends a new server to the pool
func (s *ServerPool) AddBackend(backend *Backend) {
	s.backends = append(s.backends, backend)
}

// NextPeer atomically calculates the next ALIVE backend using Round Robin
func (s *ServerPool) NextPeer() *Backend {
	next := atomic.AddUint64(&s.current, uint64(1))
	l := uint64(len(s.backends))

	for i := uint64(0); i < l; i++ {
		idx := next % l

		if s.backends[idx].IsAlive() {
			// If we had to skip dead servers to find this one, update the global counter
			// so the next request continues from this new successful index
			if i != 0 {
				atomic.StoreUint64(&s.current, next)
			}
			return s.backends[idx]
		}
		// If it's dead, increment and try the next one
		next++
	}

	// If we loop through everything and find nothing, return nil (all servers down)
	return nil
}

// lbHandler serves as the entry point for all incoming requests
func (s *ServerPool) lbHandler(w http.ResponseWriter, r *http.Request) {
	// --- DEBUGGING SNIPPET ---
	requestDump, err := httputil.DumpRequest(r, true)
	if err != nil {
		log.Println("Error dumping request:", err)
	}
	log.Printf("INCOMING REQUEST:\n%s\n", string(requestDump))
	// -------------------------

	peer := s.NextPeer()
	if peer != nil {
		log.Printf("Routing traffic to: %s\n", peer.URL)
		peer.ReverseProxy.ServeHTTP(w, r)
		return
	}
	http.Error(w, "Service not available", http.StatusServiceUnavailable)
}

// healthCheck pings the backend via a TCP connection to see if it's reachable
func (s *ServerPool) healthCheck() {
	for _, b := range s.backends {
		status := "up"

		// Attempt a TCP connection with a 2-second timeout
		timeout := 2 * time.Second
		conn, err := net.DialTimeout("tcp", b.URL.Host, timeout)

		if err != nil {
			b.SetAlive(false)
			status = "down"
		} else {
			b.SetAlive(true)
			conn.Close() // Close the test connection so we don't leak file descriptors
		}

		log.Printf("[%s] Server is %s\n", b.URL.Host, status)
	}
}

// StartHealthCheck runs the health check continuously in the background
func (s *ServerPool) StartHealthCheck() {
	// Create a ticker that fires every 10 seconds
	t := time.NewTicker(time.Second * 10)

	for {
		select {
		case <-t.C:
			s.healthCheck()
		}
	}
}

func main() {
	// 1. Define our backend servers
	serverPorts := []string{
		"http://localhost:8001",
		"http://localhost:8002",
		"http://localhost:8003",
	}

	serverPool := ServerPool{}

	// 2. Initialize the pool
	for _, port := range serverPorts {
		serverUrl, err := url.Parse(port)
		if err != nil {
			log.Fatal(err)
		}

		proxy := httputil.NewSingleHostReverseProxy(serverUrl)

		serverPool.AddBackend(&Backend{
			URL:          serverUrl,
			Alive:        true,
			ReverseProxy: proxy,
		})
		log.Printf("Configured backend: %s\n", serverUrl)
	}

	// 3. Launch the health checker in a background Goroutine
	go serverPool.StartHealthCheck()

	// 4. Route all traffic through our ServerPool handler
	http.HandleFunc("/", serverPool.lbHandler)

	// 5. Start the main infinite loop to listen for connections
	log.Println("Load Balancer started at port 8080")
	if err := http.ListenAndServe(":8080", nil); err != nil {
		log.Fatal(err)
	}
}