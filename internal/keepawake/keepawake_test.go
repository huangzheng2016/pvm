package keepawake

import (
	"sync"
	"testing"
	"time"
)

func TestManagerAcquireReleaseIdempotent(t *testing.T) {
	m := NewManager()
	m.SetActive(true)
	m.SetActive(true)
	m.SetActive(false)
	m.SetActive(false)
	m.Close()
}

func TestManagerReacquiresAfterHelperExit(t *testing.T) {
	orig := acquireAssertion
	t.Cleanup(func() { acquireAssertion = orig })

	var mu sync.Mutex
	calls := 0
	exitedChans := []chan struct{}{}
	acquireAssertion = func() (func(), <-chan struct{}, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		ch := make(chan struct{})
		exitedChans = append(exitedChans, ch)
		var once sync.Once
		return func() { once.Do(func() { close(ch) }) }, ch, nil
	}

	m := NewManager()
	m.SetActive(true)
	m.SetActive(true)
	if calls != 1 {
		t.Fatalf("acquire calls = %d, want 1", calls)
	}

	// Helper 1 dies; the very next SetActive(true) must re-acquire even if
	// the watcher goroutine has not run yet.
	close(exitedChans[0])
	m.SetActive(true)
	if calls != 2 {
		t.Fatalf("acquire calls after helper exit = %d, want 2", calls)
	}

	// Helper 2 dies and the watcher resets active asynchronously.
	close(exitedChans[1])
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		active := m.active
		m.mu.Unlock()
		if !active {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.mu.Lock()
	active := m.active
	m.mu.Unlock()
	if active {
		t.Fatal("watcher did not reset active after helper exit")
	}
	m.SetActive(true)
	if calls != 3 {
		t.Fatalf("acquire calls after watcher reset = %d, want 3", calls)
	}
	m.Close()
	if calls != 3 {
		t.Fatalf("Close acquired again: calls = %d", calls)
	}
}
