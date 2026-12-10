package main

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

type clusterDDependency struct {
	Name  string
	Check func() error
}

type clusterDReadiness struct {
	mu   sync.Mutex
	deps map[string]clusterDDependency
}

func newClusterDReadiness() *clusterDReadiness {
	return &clusterDReadiness{deps: make(map[string]clusterDDependency)}
}

func (r *clusterDReadiness) register(dep clusterDDependency) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deps[dep.Name] = dep
}

func (r *clusterDReadiness) failing() []string {
	r.mu.Lock()
	deps := make([]clusterDDependency, 0, len(r.deps))
	for _, dep := range r.deps {
		deps = append(deps, dep)
	}
	r.mu.Unlock()
	var out []string
	for _, dep := range deps {
		if dep.Check != nil {
			if err := dep.Check(); err != nil {
				out = append(out, dep.Name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (r *clusterDReadiness) ready() bool { return len(r.failing()) == 0 }

func clusterDHealthStatus() (status string, code int) {
	if len(sfuReadiness.failing()) == 0 {
		return "ready", 200
	}
	return "not_ready", 503
}

func clusterDHealthFailing() []string { return sfuReadiness.failing() }

var sfuReadiness = newClusterDReadiness()

type clusterDServerConfig struct {
	ListenAddr     string
	MaxPublishers  int
	MaxSubscribers int
	MaxRooms       int
	TokenKeyFile   string
	TURNListenAddr string
	MetricsAddr    string
	HeapLimitBytes uint64
}

func validateClusterDServerConfig(cfg clusterDServerConfig) error {
	if cfg.ListenAddr == "" {
		return errors.New("config field listen_addr is required")
	}
	if cfg.MaxPublishers < 0 {
		return fmt.Errorf("config field max_publishers is invalid: %d (must be >= 0)", cfg.MaxPublishers)
	}
	if cfg.MaxSubscribers < 0 {
		return fmt.Errorf("config field max_subscribers is invalid: %d (must be >= 0)", cfg.MaxSubscribers)
	}
	if cfg.MaxRooms < 0 {
		return fmt.Errorf("config field max_rooms is invalid: %d (must be >= 0)", cfg.MaxRooms)
	}
	if cfg.TokenKeyFile == "" {
		return errors.New("config field token_key_file is required: server refuses to start without an auth key")
	}
	if cfg.HeapLimitBytes != 0 && cfg.HeapLimitBytes < 256<<20 {
		return fmt.Errorf("config field heap_limit_bytes is invalid: %d (must be 0 or >= 256 MiB)", cfg.HeapLimitBytes)
	}
	return nil
}
