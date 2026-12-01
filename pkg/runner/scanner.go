package runner

import (
	"bytes"
	"sync"
	"time"

	"github.com/alirezaopmc/promux/pkg/watcher"
)

const (
	maxScannerLineBytes = 64 * 1024
	maxScannerTailBytes = 4 * 1024
)

type OutputScanner struct {
	mu           sync.Mutex
	buf          bytes.Buffer
	onQuotaMatch func(match watcher.LogMatch)
	Debounce     time.Duration
	lastMatchAt  time.Time
	now          func() time.Time
}

func NewOutputScanner(onQuotaMatch func(match watcher.LogMatch)) *OutputScanner {
	return &OutputScanner{
		onQuotaMatch: onQuotaMatch,
		now:          time.Now,
	}
}

func NewOutputScannerWithDebounce(debounce time.Duration, onQuotaMatch func(match watcher.LogMatch)) *OutputScanner {
	s := NewOutputScanner(onQuotaMatch)
	s.Debounce = debounce
	return s
}

func (s *OutputScanner) Write(p []byte) (n int, err error) {
	var pending []watcher.LogMatch

	s.mu.Lock()
	s.buf.Write(p)

	for {
		b := s.buf.Bytes()
		idx := bytes.IndexAny(b, "\r\n")
		if idx == -1 {
			break
		}

		line := string(b[:idx])
		// Advance past the delimiter; if "\r\n", consume both.
		consume := idx + 1
		if b[idx] == '\r' && consume < len(b) && b[consume] == '\n' {
			consume++
		}
		s.buf.Next(consume)

		if line == "" {
			continue
		}

		if match, ok := watcher.MatchQuotaLine(line); ok && s.onQuotaMatch != nil {
			nowFn := s.now
			if nowFn == nil {
				nowFn = time.Now
			}
			now := nowFn()
			if s.Debounce > 0 && !s.lastMatchAt.IsZero() && now.Sub(s.lastMatchAt) < s.Debounce {
				continue
			}
			s.lastMatchAt = now
			pending = append(pending, match)
		}
	}

	// Bound unfinished line buffer (e.g. long progress bars without \r or \n)
	if s.buf.Len() > maxScannerLineBytes {
		b := s.buf.Bytes()
		tail := make([]byte, maxScannerTailBytes)
		copy(tail, b[len(b)-maxScannerTailBytes:])
		s.buf.Reset()
		s.buf.Write(tail)
	}
	s.mu.Unlock()

	for _, match := range pending {
		s.onQuotaMatch(match)
	}

	return len(p), nil
}
