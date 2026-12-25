package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const copyChunkSize = 16 * 1024 // 16 KiB small chunks so bulk SFTP never stalls interactive SSH

// AuthRateLimiter blocks a source IP for blockDuration after maxFailures within window.
// Expired resume credentials and "already bound" rejections must NOT call RecordFailure.
type AuthRateLimiter struct {
	maxFailures   int
	window        time.Duration
	blockDuration time.Duration
	now           func() time.Time

	mu       sync.Mutex
	failures map[string][]time.Time
	blocked  map[string]time.Time
}

func NewAuthRateLimiter(maxFailures int, window, blockDuration time.Duration) *AuthRateLimiter {
	return &AuthRateLimiter{
		maxFailures:   maxFailures,
		window:        window,
		blockDuration: blockDuration,
		now:           time.Now,
		failures:      make(map[string][]time.Time),
		blocked:       make(map[string]time.Time),
	}
}

func (l *AuthRateLimiter) IsBlocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.blocked[ip]
	if !ok {
		return false
	}
	if l.now().After(until) {
		delete(l.blocked, ip)
		return false
	}
	return true
}

func (l *AuthRateLimiter) RecordFailure(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-l.window)
	prev := l.failures[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	if len(kept) >= l.maxFailures {
		l.blocked[ip] = now.Add(l.blockDuration)
		delete(l.failures, ip)
		return true
	}
	l.failures[ip] = kept
	return false
}

// StreamQuota tracks active reverse and forward data streams, reserving reservedSSH slots
// for B->laptop SSH so forward streams are capped at (maxTotal - reservedSSH).
type StreamQuota struct {
	maxTotal    int
	reservedSSH int

	mu          sync.Mutex
	paused      bool
	reverse     int
	forward     int
	activeConns map[io.Closer]struct{}
}

func NewStreamQuota(maxTotal, reservedSSH int) *StreamQuota {
	if maxTotal <= 0 {
		maxTotal = 32
	}
	if reservedSSH < 0 || reservedSSH >= maxTotal {
		reservedSSH = 4
	}
	return &StreamQuota{
		maxTotal:    maxTotal,
		reservedSSH: reservedSSH,
		activeConns: make(map[io.Closer]struct{}),
	}
}

func (q *StreamQuota) AcquireReverse(c1, c2 io.Closer) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.paused {
		return errors.New("relay is switching target")
	}
	if q.reverse+q.forward >= q.maxTotal {
		return errors.New("max concurrent streams reached")
	}
	q.reverse++
	if c1 != nil {
		q.activeConns[c1] = struct{}{}
	}
	if c2 != nil {
		q.activeConns[c2] = struct{}{}
	}
	return nil
}

func (q *StreamQuota) ReleaseReverse(c1, c2 io.Closer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.reverse > 0 {
		q.reverse--
	}
	if c1 != nil {
		delete(q.activeConns, c1)
	}
	if c2 != nil {
		delete(q.activeConns, c2)
	}
}

func (q *StreamQuota) AcquireForward(c1, c2 io.Closer) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.paused {
		return errors.New("relay is switching target")
	}
	maxForward := q.maxTotal - q.reservedSSH
	if q.forward >= maxForward || q.reverse+q.forward >= q.maxTotal {
		return errors.New("max forward streams reached (SSH slots reserved)")
	}
	q.forward++
	if c1 != nil {
		q.activeConns[c1] = struct{}{}
	}
	if c2 != nil {
		q.activeConns[c2] = struct{}{}
	}
	return nil
}

func (q *StreamQuota) ReleaseForward(c1, c2 io.Closer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.forward > 0 {
		q.forward--
	}
	if c1 != nil {
		delete(q.activeConns, c1)
	}
	if c2 != nil {
		delete(q.activeConns, c2)
	}
}

// PauseAndDrain blocks new stream admissions and closes every currently open data stream.
func (q *StreamQuota) PauseAndDrain() {
	q.mu.Lock()
	q.paused = true
	toClose := make([]io.Closer, 0, len(q.activeConns))
	for c := range q.activeConns {
		toClose = append(toClose, c)
	}
	q.mu.Unlock()

	for _, c := range toClose {
		_ = c.Close()
	}
}

// Resume re-enables stream admission after a target cutover completes.
func (q *StreamQuota) Resume() {
	q.mu.Lock()
	q.paused = false
	q.mu.Unlock()
}

// BandwidthLimiter applies a shared token-bucket byte rate cap across data streams.
// bytesPerSec <= 0 disables throttling.
type BandwidthLimiter struct {
	bytesPerSec float64
	burst       float64

	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func NewBandwidthLimiter(mbPerSec int) *BandwidthLimiter {
	if mbPerSec <= 0 {
		return &BandwidthLimiter{}
	}
	bps := float64(mbPerSec) * 1024 * 1024
	burst := bps / 4
	if burst < float64(copyChunkSize*4) {
		burst = float64(copyChunkSize * 4)
	}
	return &BandwidthLimiter{
		bytesPerSec: bps,
		burst:       burst,
		tokens:      burst,
		last:        time.Now(),
	}
}

func (b *BandwidthLimiter) Wait(ctx context.Context, n int) error {
	if b == nil || b.bytesPerSec <= 0 || n <= 0 {
		return nil
	}
	need := float64(n)
	for {
		b.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * b.bytesPerSec
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
			b.last = now
		}
		if b.tokens >= need {
			b.tokens -= need
			b.mu.Unlock()
			return nil
		}
		waitSec := (need - b.tokens) / b.bytesPerSec
		b.mu.Unlock()

		timer := time.NewTimer(time.Duration(waitSec * float64(time.Second)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// CopyChunked copies from src to dst in 16 KiB chunks, optionally rate-limited.
func CopyChunked(ctx context.Context, dst io.Writer, src io.Reader, lim *BandwidthLimiter) (int64, error) {
	buf := make([]byte, copyChunkSize)
	var total int64
	for {
		nr, rerr := src.Read(buf)
		if nr > 0 {
			if err := lim.Wait(ctx, nr); err != nil {
				return total, err
			}
			nw, werr := dst.Write(buf[:nr])
			total += int64(nw)
			if werr != nil {
				return total, werr
			}
			if nr != nw {
				return total, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return total, nil
			}
			return total, rerr
		}
	}
}

// EnableTCPKeepAlive enables OS TCP keepalive on TCP connections to clear dead sockets.
func EnableTCPKeepAlive(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(15 * time.Second)
	}
}
