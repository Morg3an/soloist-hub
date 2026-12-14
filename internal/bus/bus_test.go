package bus

import (
	"testing"
	"time"
)

func TestFanOut(t *testing.T) {
	b := New[int]()
	s1, s2 := b.Subscribe(4, Drop), b.Subscribe(4, Block)
	b.Publish(1)
	b.Publish(2)
	for _, s := range []*Sub[int]{s1, s2} {
		if got := []int{<-s.C, <-s.C}; got[0] != 1 || got[1] != 2 {
			t.Fatalf("got %v, want [1 2] in order", got)
		}
	}
}

func TestSlowDropSubscriberIsClosed(t *testing.T) {
	b := New[int]()
	s := b.Subscribe(1, Drop)
	b.Publish(1)
	b.Publish(2) // buffer full: s is dropped
	if v := <-s.C; v != 1 {
		t.Fatalf("got %d, want buffered 1", v)
	}
	if _, ok := <-s.C; ok {
		t.Fatal("dropped subscriber's channel should be closed")
	}
	if b.Dropped() != 1 {
		t.Fatalf("Dropped() = %d, want 1", b.Dropped())
	}
	b.Unsubscribe(s) // no double close panic
	b.Publish(3)     // no send on closed channel
}

func TestBlockSubscriberWaitsAndCounts(t *testing.T) {
	b := New[int]()
	s := b.Subscribe(1, Block)
	b.Publish(1)
	done := make(chan struct{})
	go func() { b.Publish(2); close(done) }()
	select {
	case <-done:
		t.Fatal("Publish should block while a Block subscriber is full")
	case <-time.After(20 * time.Millisecond):
	}
	<-s.C
	<-done
	if v := <-s.C; v != 2 {
		t.Fatalf("got %d, want 2", v)
	}
	if b.Blocked() != 1 {
		t.Fatalf("Blocked() = %d, want 1", b.Blocked())
	}
}

func TestUnsubscribeTwice(t *testing.T) {
	b := New[int]()
	s := b.Subscribe(1, Drop)
	b.Unsubscribe(s)
	b.Unsubscribe(s)
	if _, ok := <-s.C; ok {
		t.Fatal("channel should be closed")
	}
}
