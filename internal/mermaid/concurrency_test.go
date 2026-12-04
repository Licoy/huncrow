package mermaid

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/firede/limu/scene"
)

func testScene() *scene.Scene {
	return &scene.Scene{Type: "flowchart", Width: 100, Height: 60}
}

func TestGetCoalescesConcurrentRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const requests = 12
		r := NewRenderer(t.Context(), nil)
		release := make(chan struct{})
		releaseBackend := sync.OnceFunc(func() { close(release) })
		defer releaseBackend()
		want := testScene()
		var calls atomic.Int32
		r.layout = func(string, LayoutOptions) (*scene.Scene, error) {
			if calls.Add(1) == 1 {
				<-release
			}
			return want, nil
		}
		var notified [requests]atomic.Int32
		for i := range requests {
			go func() {
				if sc, err, ready := r.Get("diagram", LayoutOptions{}, func() { notified[i].Add(1) }); ready || sc != nil || err != nil {
					t.Errorf("initial Get = %v, %v, ready %t", sc, err, ready)
				}
			}()
		}
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("backend calls for %d concurrent Gets = %d, want 1", requests, got)
		}
		for i := range notified {
			if got := notified[i].Load(); got != 0 {
				t.Fatalf("notify %d called %d times before rendering finished", i, got)
			}
		}
		releaseBackend()
		synctest.Wait()
		for i := range notified {
			if got := notified[i].Load(); got != 1 {
				t.Errorf("notify %d called %d times, want 1", i, got)
			}
		}
		if sc, err, ready := r.Get("diagram", LayoutOptions{}, nil); !ready || sc != want || err != nil {
			t.Fatalf("Get after notify = %v, %v, ready %t", sc, err, ready)
		}
	})
}

func TestRenderTimeoutKeepsGlobalSlots(t *testing.T) {
	release := make(chan struct{})
	releaseBackend := sync.OnceFunc(func() { close(release) })
	defer releaseBackend()
	started := make(chan struct{}, 2)
	results := make(chan error, 2)
	var renderers [2]*Renderer
	for i := range renderers {
		r := NewRenderer(t.Context(), nil)
		r.layout = func(string, LayoutOptions) (*scene.Scene, error) {
			started <- struct{}{}
			<-release
			return testScene(), nil
		}
		renderers[i] = r
		go func() {
			_, err := r.Render(t.Context(), "slow diagram", LayoutOptions{})
			results <- err
		}()
	}
	for range renderers {
		waitForRenderSignal(t, started)
	}
	// Results arrive in either order; check the caches only after both.
	for range renderers {
		assertRenderError(t, waitForRenderSignal(t, results), ErrFailed)
	}
	for _, r := range renderers {
		if _, err, ready := r.Get("slow diagram", LayoutOptions{}, nil); !ready {
			t.Fatal("timeout was not cached")
		} else {
			assertRenderError(t, err, ErrFailed)
		}
	}
	third := NewRenderer(t.Context(), nil)
	thirdStarted := make(chan struct{}, 1)
	want := testScene()
	third.layout = func(string, LayoutOptions) (*scene.Scene, error) {
		thirdStarted <- struct{}{}
		return want, nil
	}
	notified := make(chan struct{}, 1)
	if _, _, ready := third.Get("third diagram", LayoutOptions{}, func() { notified <- struct{}{} }); ready {
		t.Fatal("initial Get for third renderer is unexpectedly ready")
	}
	select {
	case <-thirdStarted:
		t.Fatal("third backend started while the two timed-out renders were still running")
	case <-time.After(50 * time.Millisecond):
	}
	releaseBackend()
	waitForRenderSignal(t, thirdStarted)
	waitForRenderSignal(t, notified)
	if sc, err, ready := third.Get("third diagram", LayoutOptions{}, nil); !ready || sc != want || err != nil {
		t.Fatalf("third Get after releasing slots = %v, %v, ready %t", sc, err, ready)
	}
}

func TestRenderCancellationIsNotCached(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRenderer(t.Context(), nil)
		release := make(chan struct{})
		releaseBackend := sync.OnceFunc(func() { close(release) })
		defer releaseBackend()
		var calls atomic.Int32
		r.layout = func(string, LayoutOptions) (*scene.Scene, error) {
			calls.Add(1)
			<-release
			return testScene(), nil
		}
		caller, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := r.Render(caller, "diagram", LayoutOptions{})
			result <- err
		}()
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("backend calls before cancellation = %d, want 1", got)
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if err != caller.Err() {
				t.Fatalf("Render error = %v, want %v", err, caller.Err())
			}
		default:
			t.Fatal("Render waited for the backend after its context was canceled")
		}
		releaseBackend()
		synctest.Wait()
		if _, err := r.Render(t.Context(), "diagram", LayoutOptions{}); err != nil || calls.Load() != 2 {
			t.Fatalf("Render after cancellation returned %v after %d backend calls, want a fresh render", err, calls.Load())
		}
	})
}

func TestRenderCancellationPreservesSharedGet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRenderer(t.Context(), nil)
		release := make(chan struct{})
		releaseBackend := sync.OnceFunc(func() { close(release) })
		defer releaseBackend()
		want := testScene()
		var calls, notified atomic.Int32
		r.layout = func(string, LayoutOptions) (*scene.Scene, error) {
			calls.Add(1)
			<-release
			return want, nil
		}
		caller, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := r.Render(caller, "diagram", LayoutOptions{})
			result <- err
		}()
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("backend calls before Get = %d, want 1", got)
		}
		if _, err, ready := r.Get("diagram", LayoutOptions{}, func() { notified.Add(1) }); ready || err != nil {
			t.Fatalf("Get while Render is active = ready %t, error %v", ready, err)
		}
		cancel()
		synctest.Wait()
		select {
		case err := <-result:
			if err != caller.Err() {
				t.Fatalf("Render error = %v, want %v", err, caller.Err())
			}
		default:
			t.Fatal("Render waited for the backend after its context was canceled")
		}
		if got := notified.Load(); got != 0 {
			t.Fatalf("Get notified %d times before the backend finished", got)
		}
		releaseBackend()
		synctest.Wait()
		if calls.Load() != 1 || notified.Load() != 1 {
			t.Fatalf("backend called %d times, Get notified %d times, want once each", calls.Load(), notified.Load())
		}
		if sc, err, ready := r.Get("diagram", LayoutOptions{}, nil); !ready || sc != want || err != nil {
			t.Fatalf("Get after notify = %v, %v, ready %t", sc, err, ready)
		}
	})
}

func TestRendererCancellationPreventsNewWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		r := NewRenderer(ctx, nil)
		var calls atomic.Int32
		r.layout = func(string, LayoutOptions) (*scene.Scene, error) {
			calls.Add(1)
			return testScene(), nil
		}
		cancel()
		if _, err := r.Render(t.Context(), "new diagram", LayoutOptions{}); err != ctx.Err() {
			t.Fatalf("Render error with stopped renderer = %v, want %v", err, ctx.Err())
		}
		r.Get("other diagram", LayoutOptions{}, nil)
		synctest.Wait()
		if got := calls.Load(); got != 0 {
			t.Fatalf("backend calls after renderer cancellation = %d, want 0", got)
		}
	})
}

func waitForRenderSignal[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for renderer")
		var zero T
		return zero
	}
}
