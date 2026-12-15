package ratelimit

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestLimiterBurstRefillAndKeys(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	l := New(c, 30, 5) // control class: 30/min, burst 5
	for i := range 5 {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	ok, wait := l.Allow("a")
	if ok || wait != 2*time.Second {
		t.Fatalf("6th: ok=%v wait=%v, want refused with 2s wait", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("other key affected")
	}
	c.add(2*time.Second - time.Millisecond)
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("refilled too early")
	}
	c.add(time.Millisecond)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("not refilled after 2s")
	}
}

func TestLimiterForgetsIdleKeys(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	l := New(c, 60, 1)
	for i := range sweepAt {
		l.Allow(fmt.Sprint(i))
	}
	c.add(idleAfter + time.Second)
	l.Allow("new")
	if len(l.keys) != 1 {
		t.Fatalf("%d keys kept, want 1", len(l.keys))
	}
}

func TestLockoutDoubles(t *testing.T) {
	c := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	l := NewLockout(c, 5, 5)
	for range 5 {
		l.Fail("ip")
	}
	if blocked, _ := l.Blocked("ip"); blocked {
		t.Fatal("locked out within the failure budget")
	}
	l.Fail("ip") // 6th failure in a minute
	if blocked, d := l.Blocked("ip"); !blocked || d != time.Minute {
		t.Fatalf("blocked=%v for %v, want 1m", blocked, d)
	}
	if blocked, _ := l.Blocked("other"); blocked {
		t.Fatal("other IP locked out")
	}
	c.add(time.Minute) // lockout over; the bucket refilled 5 failures in that minute
	for range 6 {
		l.Fail("ip")
	}
	if _, d := l.Blocked("ip"); d != 2*time.Minute {
		t.Fatalf("second lockout %v, want 2m", d)
	}
	for range 10 {
		c.add(time.Hour)
		for range 7 {
			l.Fail("ip")
		}
	}
	if _, d := l.Blocked("ip"); d != time.Hour {
		t.Fatalf("lockout %v, want capped at 1h", d)
	}
	l.Success("ip")
	if blocked, _ := l.Blocked("ip"); blocked {
		t.Fatal("success did not clear the lockout")
	}
}
