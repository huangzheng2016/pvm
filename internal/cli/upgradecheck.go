package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/buildinfo"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/paths"
)

type upgradeCheckCache struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
}

// Update checks must not delay or disrupt routine commands.
func MaybeNotifyUpgrade() {
	if os.Getenv("PVM_NO_UPDATE_CHECK") == "1" || buildinfo.Version == "dev" {
		return
	}
	p, err := paths.Default()
	if err != nil {
		return
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil || (os.Getenv("PVM_UPDATE_CHECK") != "1" && !cfg.UpdateCheck) {
		return
	}
	cacheFile := filepath.Join(p.Run, "version-check.json")
	cache := refreshUpgradeCheck(cacheFile, time.Now(), func() (string, error) { return latestReleaseTag(&http.Client{Timeout: 3 * time.Second}) })
	if cache.Latest != "" && versionNewer(cache.Latest, buildinfo.Version) {
		fmt.Fprintf(os.Stderr, "pvm %s is available (current %s); run `pvm upgrade` to update\n", cache.Latest, buildinfo.Version)
	}
}

func refreshUpgradeCheck(cacheFile string, now time.Time, fetch func() (string, error)) upgradeCheckCache {
	var cache upgradeCheckCache
	if data, err := os.ReadFile(cacheFile); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	if now.Sub(cache.CheckedAt) > 24*time.Hour {
		latest, err := fetch()
		cache.CheckedAt = now
		if err == nil {
			cache.Latest = latest
		}
		if data, err := json.Marshal(cache); err == nil {
			_ = os.MkdirAll(filepath.Dir(cacheFile), 0o700)
			_ = fsutil.AtomicWrite(cacheFile, data, 0o600)
		}
	}
	return cache
}

// A release outranks a pre-release with the same numeric version.
func versionNewer(a, b string) bool {
	at, apre := parseVersion(a)
	bt, bpre := parseVersion(b)
	if at != bt {
		return at > bt
	}
	return bpre && !apre
}

func parseVersion(v string) (int, bool) {
	v = strings.TrimPrefix(v, "v")
	pre := false
	if i := strings.IndexByte(v, '-'); i >= 0 {
		pre = true
		v = v[:i]
	}
	var n int
	for _, part := range strings.Split(v, ".") {
		num, err := strconv.Atoi(part)
		if err != nil {
			return 0, false
		}
		n = n*1000 + num
	}
	return n, pre
}

// saveUpgradeCheckCache records the latest release tag discovered by an
// explicit `pvm upgrade --check` so Desktop can read it without another query.
func saveUpgradeCheckCache(p *paths.Paths, latest string) {
	if p == nil || latest == "" {
		return
	}
	cacheFile := filepath.Join(p.Run, "version-check.json")
	if data, err := json.Marshal(upgradeCheckCache{CheckedAt: time.Now(), Latest: latest}); err == nil {
		_ = os.MkdirAll(filepath.Dir(cacheFile), 0o700)
		_ = fsutil.AtomicWrite(cacheFile, data, 0o600)
	}
}

// CachedUpgrade returns the release the last update check found when it
// is newer than this pvm, or "". It never fetches.
func CachedUpgrade(p *paths.Paths) string {
	var cache upgradeCheckCache
	data, err := os.ReadFile(filepath.Join(p.Run, "version-check.json"))
	if err != nil || json.Unmarshal(data, &cache) != nil || buildinfo.Version == "dev" {
		return ""
	}
	if cache.Latest != "" && versionNewer(cache.Latest, buildinfo.Version) {
		return cache.Latest
	}
	return ""
}
