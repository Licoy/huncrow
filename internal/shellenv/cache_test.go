package shellenv

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheDeduplicatesAndCaches(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	c := &Cache{
		resolve: func(ctx context.Context, timeout time.Duration) ([]string, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			return []string{"PATH=/custom/bin", "LANG=C.UTF-8"}, nil
		},
	}

	const waiters = 8
	results := make([][]string, waiters)
	errs := make([]error, waiters)
	var wg sync.WaitGroup
	for i := range waiters {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = c.Resolve(t.Context(), 2*time.Second)
		}(i)
	}

	<-started
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("resolve calls = %d, want 1", got)
	}
	want := []string{"PATH=/custom/bin", "LANG=C.UTF-8"}
	for i := range waiters {
		if errs[i] != nil || !slices.Equal(results[i], want) {
			t.Fatalf("waiter %d = (%q, %v), want (%q, nil)", i, results[i], errs[i], want)
		}
	}

	// Mutating a returned slice must not mutate the cached value.
	results[0][0] = "PATH=/mutated"
	cached, err := c.Resolve(t.Context(), 2*time.Second)
	if err != nil || !slices.Equal(cached, want) {
		t.Fatalf("cached Resolve = (%q, %v), want (%q, nil)", cached, err, want)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("resolve calls after cache hit = %d, want 1", got)
	}
}

func TestCacheDoesNotCacheErrorsOrEmpty(t *testing.T) {
	var attempt atomic.Int32
	boom := errors.New("shell failed")
	c := &Cache{
		resolve: func(ctx context.Context, timeout time.Duration) ([]string, error) {
			switch attempt.Add(1) {
			case 1:
				return nil, boom
			case 2:
				return nil, nil
			default:
				return []string{"PATH=/ok"}, nil
			}
		},
	}

	if env, err := c.Resolve(t.Context(), time.Second); !errors.Is(err, boom) || env != nil {
		t.Fatalf("first attempt = (%q, %v), want (nil, %v)", env, err, boom)
	}
	if env, err := c.Resolve(t.Context(), time.Second); err != nil || len(env) != 0 {
		t.Fatalf("second attempt = (%q, %v), want (empty, nil)", env, err)
	}
	want := []string{"PATH=/ok"}
	if env, err := c.Resolve(t.Context(), time.Second); err != nil || !slices.Equal(env, want) {
		t.Fatalf("third attempt = (%q, %v), want (%q, nil)", env, err, want)
	}
	if env, err := c.Resolve(t.Context(), time.Second); err != nil || !slices.Equal(env, want) {
		t.Fatalf("fourth attempt = (%q, %v), want (%q, nil)", env, err, want)
	}
	if got := attempt.Load(); got != 3 {
		t.Fatalf("resolve attempts = %d, want 3", got)
	}
}

func TestCacheWaiterCancelDoesNotAbortSiblings(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	c := &Cache{
		resolve: func(ctx context.Context, timeout time.Duration) ([]string, error) {
			close(started)
			<-release
			return []string{"PATH=/shared"}, nil
		},
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceledErr := make(chan error, 1)
	go func() {
		_, err := c.Resolve(cancelCtx, 2*time.Second)
		canceledErr <- err
	}()

	<-started
	siblingRes := make(chan []string, 1)
	siblingErr := make(chan error, 1)
	go func() {
		env, err := c.Resolve(t.Context(), 2*time.Second)
		siblingRes <- env
		siblingErr <- err
	}()

	time.Sleep(15 * time.Millisecond)
	cancel()
	if err := <-canceledErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
	}

	close(release)
	if err := <-siblingErr; err != nil {
		t.Fatalf("sibling waiter err = %v, want nil", err)
	}
	if got, want := <-siblingRes, []string{"PATH=/shared"}; !slices.Equal(got, want) {
		t.Fatalf("sibling waiter env = %q, want %q", got, want)
	}
}
