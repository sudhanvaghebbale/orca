package auth

import (
	"testing"
	"time"
)

func testLimiter(perClient, overall int) (*Limiter, *time.Time) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := NewLimiter(perClient, overall, 10*time.Minute)
	l.now = func() time.Time { return now }
	return l, &now
}

func TestLimiterBlocksAfterLimitAndRecovers(t *testing.T) {
	l, now := testLimiter(3, 100)
	for i := 0; i < 3; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("attempt %d blocked early", i)
		}
		l.Fail("a")
		*now = now.Add(time.Minute)
	}
	ok, wait := l.Allow("a")
	if ok {
		t.Fatal("fourth attempt should be blocked")
	}
	// The oldest failure was 3 minutes ago, so 7 minutes remain.
	if wait != 7*time.Minute {
		t.Errorf("retryAfter = %v, want 7m", wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Error("another client must not be affected")
	}
	*now = now.Add(7 * time.Minute)
	if ok, _ := l.Allow("a"); !ok {
		t.Error("should be allowed once the oldest failure ages out")
	}
}

func TestLimiterOverallLimitCoversManyClients(t *testing.T) {
	l, _ := testLimiter(3, 5)
	for i := 0; i < 5; i++ {
		l.Fail(string(rune('a' + i)))
	}
	if ok, _ := l.Allow("z"); ok {
		t.Error("a fresh client should be blocked once the overall limit is reached")
	}
}

func TestLimiterSucceedForgetsClient(t *testing.T) {
	l, _ := testLimiter(2, 100)
	l.Fail("a")
	l.Succeed("a")
	l.Fail("a")
	if ok, _ := l.Allow("a"); !ok {
		t.Error("a success should reset the client's count")
	}
}

func TestLimiterMapStaysBounded(t *testing.T) {
	l, _ := testLimiter(3, 1_000_000)
	l.maxKeys = 50
	for i := 0; i < 500; i++ {
		l.Fail(time.Duration(i).String())
	}
	if len(l.clients) > 50 {
		t.Errorf("%d tracked clients, want at most 50", len(l.clients))
	}
}
