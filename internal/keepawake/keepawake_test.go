package keepawake

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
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

func TestHelperExitsWhenWatchedPIDDies(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("unix helper test")
	}
	watched := exec.Command("sleep", "30")
	if err := watched.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { watched.Process.Kill(); watched.Wait() }()

	var rel func()
	var done <-chan struct{}
	var err error
	if runtime.GOOS == "darwin" {
		if _, statErr := os.Stat("/usr/bin/caffeinate"); statErr != nil {
			t.Skip("caffeinate unavailable")
		}
		rel, done, err = startHelper("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(watched.Process.Pid))
	} else {
		if _, lookErr := exec.LookPath("tail"); lookErr != nil {
			t.Skip("tail unavailable")
		}
		rel, done, err = startHelper("tail", "--pid="+strconv.Itoa(watched.Process.Pid), "-f", "/dev/null")
	}
	if err != nil {
		t.Fatalf("startHelper: %v", err)
	}
	defer rel()

	watched.Process.Kill()
	watched.Wait()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("helper did not exit after watched pid died")
	}
}
