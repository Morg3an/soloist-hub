// Package bus is a small typed in-process pub/sub with bounded per-subscriber buffers.
package bus

import (
	"sync"
	"sync/atomic"
)

// Policy decides what happens when a subscriber's buffer is full.
type Policy int

const (
	// Drop closes the subscriber's channel when its buffer is full; it must resubscribe
	// and rebuild from a snapshot (SSE clients).
	Drop Policy = iota
	// Block makes Publish wait for the subscriber (logger, state). Last resort; counted.
	// A Block subscriber must keep reading until it Unsubscribes, or Publish hangs.
	Block
)

// Bus fans every published value out to all subscribers.
// shortcut: one mutex instead of an owner goroutine; Publish holds it while fanning out,
// which is exactly the "Block blocks the bus" semantics we want. Revisit if subscribe churn grows.
type Bus[T any] struct {
	mu      sync.Mutex
	subs    map[*Sub[T]]struct{}
	dropped atomic.Uint64 // subscribers dropped for being slow
	blocked atomic.Uint64 // publishes that had to wait for a Block subscriber
}

// Sub is one subscription. Read from C; it is closed on Unsubscribe or when dropped.
type Sub[T any] struct {
	C      <-chan T
	ch     chan T
	policy Policy
}

// New returns an empty bus.
func New[T any]() *Bus[T] {
	return &Bus[T]{subs: map[*Sub[T]]struct{}{}}
}

// Subscribe adds a subscriber with a buffer of size buf (minimum 1).
func (b *Bus[T]) Subscribe(buf int, p Policy) *Sub[T] {
	ch := make(chan T, max(buf, 1))
	s := &Sub[T]{C: ch, ch: ch, policy: p}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s
}

// Unsubscribe removes s and closes its channel. Safe to call more than once.
func (b *Bus[T]) Unsubscribe(s *Sub[T]) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.subs[s]; ok {
		delete(b.subs, s)
		close(s.ch)
	}
}

// Publish delivers v to every subscriber.
func (b *Bus[T]) Publish(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs {
		select {
		case s.ch <- v:
			continue
		default:
		}
		if s.policy == Block {
			b.blocked.Add(1)
			s.ch <- v
			continue
		}
		delete(b.subs, s)
		close(s.ch)
		b.dropped.Add(1)
	}
}

// Dropped is the number of subscribers dropped for being too slow.
func (b *Bus[T]) Dropped() uint64 { return b.dropped.Load() }

// Blocked is the number of times Publish had to wait for a Block subscriber.
func (b *Bus[T]) Blocked() uint64 { return b.blocked.Load() }
