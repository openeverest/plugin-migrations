package migration

import (
	"context"
	"sync"
)

type recordLock struct {
	held chan struct{}
	refs int
}

type recordLocks struct {
	mu      sync.Mutex
	entries map[string]*recordLock
}

// acquire counts waiters as well as holders so removing an unused entry cannot
// give concurrent operations on the same migration different locks.
func (l *recordLocks) acquire(ctx context.Context, id string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.entries == nil {
		l.entries = make(map[string]*recordLock)
	}
	entry := l.entries[id]
	if entry == nil {
		entry = &recordLock{held: make(chan struct{}, 1)}
		l.entries[id] = entry
	}
	entry.refs++
	l.mu.Unlock()

	drop := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.entries, id)
		}
	}
	select {
	case entry.held <- struct{}{}:
		return func() { <-entry.held; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
