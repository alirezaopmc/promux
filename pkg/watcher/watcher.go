package watcher

import (
	"bufio"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/alirezaopmc/promux/pkg/auth"
	"github.com/alirezaopmc/promux/pkg/config"
	"github.com/alirezaopmc/promux/pkg/failover"
	"github.com/alirezaopmc/promux/pkg/quota"
	"github.com/alirezaopmc/promux/pkg/storage"
)

const maxLogLineBytes = 1024 * 1024 // 1 MiB

var (
	primeAllEligible = quota.PrimeAllEligibleWithFilter
	logPrintf        = log.Printf
)

type LogWatcher struct {
	Storage       *storage.StorageEngine
	Failover      *failover.FailoverEngine
	GeminiHome    string
	CustomLogs    []string
	PollInterval  time.Duration
	PrimeInterval time.Duration
	AutoPrime     bool
	Cache         *quota.QuotaCache
	offsets       map[string]int64
	inodes        map[string]uint64
	failedPrimes  map[string]time.Time
	mu            sync.Mutex
}

func NewLogWatcher(storage *storage.StorageEngine, failover *failover.FailoverEngine, geminiHome string) *LogWatcher {
	if geminiHome == "" && storage != nil {
		geminiHome = storage.GeminiHome
	}
	if geminiHome == "" {
		geminiHome = config.GeminiHome()
	}

	w := &LogWatcher{
		Storage:       storage,
		Failover:      failover,
		GeminiHome:    geminiHome,
		PollInterval:  config.DefaultPollInterval,
		PrimeInterval: config.DefaultPrimeInterval,
		offsets:       make(map[string]int64),
		inodes:        make(map[string]uint64),
		failedPrimes:  make(map[string]time.Time),
	}
	if storage != nil {
		w.Cache = quota.NewCache(storage.Home)
	}
	return w
}

func (w *LogWatcher) GetLogFiles() []string {
	if len(w.CustomLogs) > 0 {
		var res []string
		for _, f := range w.CustomLogs {
			if _, err := os.Stat(f); err == nil {
				res = append(res, f)
			}
		}
		return res
	}

	var files []string
	cliLog := config.CLILogFile(w.GeminiHome)
	if _, err := os.Stat(cliLog); err == nil {
		files = append(files, cliLog)
	}

	logDir := config.LogDir(w.GeminiHome)
	entries, err := os.ReadDir(logDir)
	if err == nil {
		type fileWithTime struct {
			path  string
			mtime time.Time
		}
		var logs []fileWithTime
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".log" {
				p := filepath.Join(logDir, e.Name())
				if fi, err := e.Info(); err == nil {
					logs = append(logs, fileWithTime{path: p, mtime: fi.ModTime()})
				}
			}
		}

		sort.Slice(logs, func(i, j int) bool {
			return logs[i].mtime.After(logs[j].mtime)
		})

		count := 5
		if len(logs) < count {
			count = len(logs)
		}
		for i := 0; i < count; i++ {
			files = append(files, logs[i].path)
		}
	}

	// Deduplicate
	seen := make(map[string]bool)
	var deduped []string
	for _, f := range files {
		if !seen[f] {
			seen[f] = true
			deduped = append(deduped, f)
		}
	}
	return deduped
}

func (w *LogWatcher) InitOffsets() {
	w.mu.Lock()
	defer w.mu.Unlock()

	for _, f := range w.GetLogFiles() {
		fi, err := os.Stat(f)
		if err == nil {
			w.offsets[f] = fi.Size()
			w.inodes[f] = getFileInode(fi)
		} else {
			w.offsets[f] = 0
			w.inodes[f] = 0
		}
	}
}

func (w *LogWatcher) RunOnce() ([]LogMatch, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	var matches []LogMatch
	files := w.GetLogFiles()
	activeSet := make(map[string]struct{}, len(files))

	for _, path := range files {
		activeSet[path] = struct{}{}

		fi, err := os.Stat(path)
		if err != nil {
			continue
		}

		size := fi.Size()
		ino := getFileInode(fi)

		prevOffset, ok := w.offsets[path]
		prevIno := w.inodes[path]

		// Handle rotation or truncation
		if !ok || size < prevOffset || (ino != 0 && prevIno != 0 && ino != prevIno) {
			prevOffset = 0
		}

		if size == prevOffset {
			w.offsets[path] = size
			w.inodes[path] = ino
			continue
		}

		f, err := os.Open(path)
		if err != nil {
			logPrintf("[watcher] Error opening %s: %v", path, err)
			continue
		}

		if _, err := f.Seek(prevOffset, io.SeekStart); err != nil {
			_ = f.Close()
			logPrintf("[watcher] Error seeking %s: %v", path, err)
			continue
		}

		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), maxLogLineBytes)
		for scanner.Scan() {
			if m, matched := MatchQuotaLine(scanner.Text()); matched {
				m.FilePath = path
				matches = append(matches, m)
			}
		}

		scanErr := scanner.Err()
		_ = f.Close()

		if scanErr != nil {
			logPrintf("[watcher] Error scanning %s (offset not advanced): %v", path, scanErr)
			continue
		}

		w.offsets[path] = size
		w.inodes[path] = ino
	}

	// Prune deleted or rotated-out paths from tracking maps.
	for path := range w.offsets {
		if _, active := activeSet[path]; !active {
			delete(w.offsets, path)
			delete(w.inodes, path)
		}
	}

	return matches, nil
}

func (w *LogWatcher) checkAutoPrime(ctx context.Context) {
	if !w.AutoPrime || w.Storage == nil {
		return
	}

	if w.Cache == nil {
		w.Cache = quota.NewCache(w.Storage.Home)
	}

	results, err := primeAllEligible(ctx, w.Storage, w.Cache, false, func(name string) bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		if failedAt, exists := w.failedPrimes[name]; exists {
			if time.Since(failedAt) < 15*time.Minute {
				return true
			}
		}
		return false
	})
	if err != nil {
		logPrintf("[auto-prime] Error checking accounts for priming: %v", err)
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range results {
		if r.Primed {
			delete(w.failedPrimes, r.Account)
			if r.Error != "" {
				logPrintf("[auto-prime] Primed account %s (warning: %s)", r.Account, r.Error)
			} else {
				logPrintf("[auto-prime] Primed account %s", r.Account)
			}
		} else if r.Error != "" {
			w.failedPrimes[r.Account] = time.Now()
			logPrintf("[auto-prime] Failed to prime account %s: %s (backing off 15m)", r.Account, r.Error)
		}
	}
}

// refreshSavedTokens renews every saved profile whose access token has expired. The vault is shared
// and any profile can become the Hub active one, so standby profiles are kept fresh too. Renewal of
// the Hub active profile also updates the Hub live token file.
func (w *LogWatcher) refreshSavedTokens(ctx context.Context) {
	if w.Storage == nil {
		return
	}

	state, err := w.Storage.LoadState()
	if err != nil {
		logPrintf("[token-refresh] Error loading state: %v", err)
		return
	}

	names := make([]string, 0, len(state.Accounts))
	for name := range state.Accounts {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		// A revoked refresh token cannot be renewed here; retrying every tick would only spam the
		// OAuth endpoint. The profile stays flagged in `promux hub status` until it is saved again.
		if acct := state.Accounts[name]; acct != nil && acct.RefreshRevokedAt != nil {
			continue
		}
		refreshed, err := auth.RefreshAccountTokenRecorded(ctx, w.Storage, name, false)
		if err != nil {
			logPrintf("[token-refresh] Error refreshing profile %s: %v", name, err)
		} else if refreshed {
			logPrintf("[token-refresh] Proactively refreshed token for %s", name)
		}
	}
}

func (w *LogWatcher) RunForever(ctx context.Context, onMatch func(LogMatch)) error {
	w.InitOffsets()

	pollInterval := w.PollInterval
	if pollInterval <= 0 {
		pollInterval = config.DefaultPollInterval
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	tokenCheckTicker := time.NewTicker(config.DefaultProactiveRefreshInterval)
	defer tokenCheckTicker.Stop()

	primeInterval := w.PrimeInterval
	if primeInterval <= 0 {
		primeInterval = config.DefaultPrimeInterval
	}
	primeTicker := time.NewTicker(primeInterval)
	defer primeTicker.Stop()

	if w.AutoPrime {
		w.checkAutoPrime(ctx)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tokenCheckTicker.C:
			w.refreshSavedTokens(ctx)
		case <-primeTicker.C:
			if w.AutoPrime {
				w.checkAutoPrime(ctx)
			}
		case <-ticker.C:
			matches, err := w.RunOnce()
			if err != nil {
				logPrintf("[watcher] Error polling logs: %v", err)
				continue
			}

			for _, m := range matches {
				if onMatch != nil {
					onMatch(m)
				}
				if w.Failover != nil {
					mins := ParseResetMinutes(m.ResetHint)
					res, err := w.Failover.RotateNext("reactive: "+m.Pattern, mins)
					if err != nil {
						logPrintf("[failover] Rotation error: %v", err)
					} else if res != nil && !res.Success {
						logPrintf("[failover] Rotation skipped: %s", res.Reason)
					}
					break // break out of multiple matches in same tick
				}
			}
		}
	}
}
