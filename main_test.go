package main

import (
	"net/url"
	"testing"
)

// Helper function to easily create dummy backends for our tests
func makeDummyBackend(urlStr string, alive bool) *Backend {
	u, _ := url.Parse(urlStr)
	return &Backend{
		URL:   u,
		Alive: alive,
	}
}

func TestNextPeerRoundRobin(t *testing.T) {
	pool := ServerPool{}
	pool.AddBackend(makeDummyBackend("http://server1", true))
	pool.AddBackend(makeDummyBackend("http://server2", true))
	pool.AddBackend(makeDummyBackend("http://server3", true))

	// Because our atomic counter increments FIRST (starting from 0 to 1), 
	// the first returned index will be 1 (server2), then 2, then 0.
	expectedSequence := []string{"server2", "server3", "server1", "server2"}

	for i, expectedHost := range expectedSequence {
		peer := pool.NextPeer()
		if peer.URL.Host != expectedHost {
			t.Errorf("Attempt %d: expected %s, got %s", i+1, expectedHost, peer.URL.Host)
		}
	}
}

func TestNextPeerSkipsDeadServers(t *testing.T) {
	pool := ServerPool{}
	pool.AddBackend(makeDummyBackend("http://server1", true))
	pool.AddBackend(makeDummyBackend("http://server2", false)) // DEAD
	pool.AddBackend(makeDummyBackend("http://server3", true))

	// Sequence should skip server2 completely
	expectedSequence := []string{"server3", "server1", "server3"}

	for i, expectedHost := range expectedSequence {
		peer := pool.NextPeer()
		if peer.URL.Host != expectedHost {
			t.Errorf("Attempt %d: expected %s, got %s", i+1, expectedHost, peer.URL.Host)
		}
	}
}

func TestNextPeerAllServersDown(t *testing.T) {
	pool := ServerPool{}
	pool.AddBackend(makeDummyBackend("http://server1", false))
	pool.AddBackend(makeDummyBackend("http://server2", false))

	peer := pool.NextPeer()
	if peer != nil {
		t.Errorf("Expected nil when all servers are down, got %s", peer.URL.Host)
	}
}