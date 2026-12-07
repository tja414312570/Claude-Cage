package hubserver

import (
	"context"
	"sync"
	"time"
)

// The list and footer share one short-lived sample, not separate concurrent
// scans of every profile and operation file.
type inventorySnapshot struct {
	mu   sync.Mutex
	at   time.Time
	rows []instanceView
	wait chan struct{}
}

func (s *inventorySnapshot) read(ctx context.Context, sample func(context.Context) ([]instanceView, error)) ([]instanceView, error) {
	for {
		s.mu.Lock()
		if time.Since(s.at) < time.Second {
			rows := s.rows
			s.mu.Unlock()
			return rows, nil
		}
		if waiting := s.wait; waiting != nil {
			s.mu.Unlock()
			select {
			case <-waiting:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		s.wait = make(chan struct{})
		s.mu.Unlock()
		rows, err := sample(ctx)
		s.mu.Lock()
		if err == nil {
			s.rows, s.at = rows, time.Now()
		}
		close(s.wait)
		s.wait = nil
		s.mu.Unlock()
		return rows, err
	}
}
