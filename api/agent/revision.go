package agent

import "sync"

type RevisionStore struct {
	mu      sync.RWMutex
	applied int64
}

func NewRevisionStore(initial int64) *RevisionStore {
	return &RevisionStore{applied: initial}
}

func (s *RevisionStore) Get() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.applied
}

func (s *RevisionStore) Set(v int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applied = v
}
