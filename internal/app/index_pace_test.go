package app

import (
	"testing"
	"time"
)

func TestRefreshPacer(t *testing.T) {
	var p refreshPacer
	now := time.Unix(1000, 0)
	if d := p.wait(now); d != 0 {
		t.Fatalf("first refresh waits %v", d)
	}

	p.done(now, false)
	if d := p.wait(now.Add(time.Second)); d != indexRefreshGap-time.Second {
		t.Fatalf("refresh after a success waits %v", d)
	}
	if d := p.wait(now.Add(indexRefreshGap)); d != 0 {
		t.Fatalf("refresh after the gap waits %v", d)
	}

	// Failures double the wait up to its limit.
	var waits []time.Duration
	for range 7 {
		p.done(now, true)
		waits = append(waits, p.wait(now))
	}
	want := []time.Duration{4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second,
		indexRetryMax, indexRetryMax, indexRetryMax}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("waits after failures %v, want %v", waits, want)
		}
	}

	// A success resets them.
	p.done(now, false)
	p.done(now, true)
	if d := p.wait(now); d != 2*indexRefreshGap {
		t.Fatalf("first failure after a success waits %v", d)
	}
}
