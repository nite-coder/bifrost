package target

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/nite-coder/bifrost/pkg/timecache"
)

// State tracks the health of an endpoint with failure counting and timeout.
type State struct {
	mu            sync.RWMutex
	failedCount   uint
	maxFails      uint
	failTimeout   time.Duration
	failExpireAt  time.Time
	activeHealthy atomic.Bool
	failOpen      atomic.Pointer[atomic.Bool]
}

// NewState creates a new State with the given max failures and fail timeout.
func NewState(maxFails uint, failTimeout time.Duration) *State {
	s := &State{
		maxFails:    maxFails,
		failTimeout: failTimeout,
	}
	s.activeHealthy.Store(true)
	return s
}

// SetActiveHealthy sets the active health status of the endpoint.
func (s *State) SetActiveHealthy(healthy bool) {
	s.activeHealthy.Store(healthy)
}

// IsActiveHealthy returns the current active health status of the endpoint.
func (s *State) IsActiveHealthy() bool {
	return s.activeHealthy.Load()
}

// SetFailOpenFlag binds the upstream-level fail-open flag to this endpoint state.
func (s *State) SetFailOpenFlag(flag *atomic.Bool) {
	s.failOpen.Store(flag)
}

// IsAvailable returns true if the endpoint is healthy and accepting requests.
func (s *State) IsAvailable() bool {
	if fo := s.failOpen.Load(); fo != nil && !fo.Load() && !s.activeHealthy.Load() {
		return false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.maxFails == 0 {
		return true
	}
	now := timecache.Now()
	if now.After(s.failExpireAt) {
		return true
	}
	return s.failedCount < s.maxFails
}

// RecordFailure increments the failure count, resetting if past the fail timeout.
func (s *State) RecordFailure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := timecache.Now()
	if now.After(s.failExpireAt) {
		s.failExpireAt = now.Add(s.failTimeout)
		s.failedCount = 1
	} else if s.failedCount < s.maxFails {
		s.failedCount++
	}
}
