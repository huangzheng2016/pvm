package progress

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

type historyFile struct {
	Steps map[string]int64 `json:"steps"`
}

// History persists how long each named step took on this host under ~/.pvm.
type History struct {
	path     string
	lockPath string

	mu     sync.Mutex
	loaded bool
	steps  map[string]int64
}

// NewHistory returns a step-duration store backed by path and lockPath.
func NewHistory(path, lockPath string) *History {
	return &History{path: path, lockPath: lockPath}
}

func (h *History) loadLocked() {
	if h.loaded {
		return
	}
	h.loaded = true
	h.steps = map[string]int64{}
	if h.path == "" {
		return
	}
	data, err := os.ReadFile(h.path)
	if err != nil {
		return
	}
	var f historyFile
	if json.Unmarshal(data, &f) == nil && f.Steps != nil {
		for k, v := range f.Steps {
			if v > 0 {
				h.steps[k] = v
			}
		}
	}
}

// Lookup returns the previously recorded duration for key, if any.
func (h *History) Lookup(key string) (time.Duration, bool) {
	if h == nil || key == "" {
		return 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.loadLocked()
	ms := h.steps[key]
	if ms <= 0 {
		return 0, false
	}
	return time.Duration(ms) * time.Millisecond, true
}

// Record stores a completed step's duration, blending with any prior sample.
// Persistence errors are ignored so a read-only home never fails an operation.
func (h *History) Record(key string, d time.Duration) {
	if h == nil || key == "" || d <= 0 {
		return
	}
	ms := d.Milliseconds()
	if ms <= 0 {
		ms = 1
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	h.loadLocked()

	if prev := h.steps[key]; prev > 0 {
		h.steps[key] = (prev*2 + ms) / 3
	} else {
		h.steps[key] = ms
	}
	if h.path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return
	}

	var lock *fsutil.Lock
	if h.lockPath != "" {
		if err := os.MkdirAll(filepath.Dir(h.lockPath), 0o700); err == nil {
			deadline := time.Now().Add(time.Second)
			for {
				l, err := fsutil.TryLock(h.lockPath)
				if err == nil {
					lock = l
					break
				}
				if !time.Now().Before(deadline) {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	}
	if lock != nil {
		defer lock.Unlock()
	}

	// Re-read under lock so concurrent processes do not clobber each other's keys.
	merged := map[string]int64{}
	if data, err := os.ReadFile(h.path); err == nil {
		var onDisk historyFile
		if json.Unmarshal(data, &onDisk) == nil && onDisk.Steps != nil {
			for k, v := range onDisk.Steps {
				if v > 0 {
					merged[k] = v
				}
			}
		}
	}
	for k, v := range h.steps {
		if v > 0 {
			merged[k] = v
		}
	}
	if prev := merged[key]; prev > 0 && prev != h.steps[key] {
		merged[key] = (prev*2 + ms) / 3
	} else {
		merged[key] = h.steps[key]
	}
	h.steps = merged

	raw, err := json.MarshalIndent(historyFile{Steps: merged}, "", "  ")
	if err != nil {
		return
	}
	_ = fsutil.AtomicWrite(h.path, append(raw, '\n'), 0o600)
}
