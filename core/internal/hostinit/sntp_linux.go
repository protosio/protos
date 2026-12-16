//go:build linux

package hostinit

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

const sntpStepThreshold = 25 * time.Millisecond

// SyncClockOnce queries SNTP servers in order and steps CLOCK_REALTIME if the measured
// offset exceeds sntpStepThreshold. Returns the first valid SNTPResult.
func SyncClockOnce(ctx context.Context, servers []string, logf func(string, ...any)) (SNTPResult, error) {
	if len(servers) == 0 {
		servers = DefaultSNTPServers
	}
	var lastErr error
	for _, srv := range servers {
		qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		res, err := QuerySNTP(qCtx, srv)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}

		stepped := false
		if res.Offset > sntpStepThreshold || res.Offset < -sntpStepThreshold {
			ts := unix.NsecToTimespec(res.Now.UnixNano())
			if err := unix.ClockSettime(unix.CLOCK_REALTIME, &ts); err != nil {
				return res, fmt.Errorf("ClockSettime(%s): %w", res.Now.Format(time.RFC3339Nano), err)
			}
			stepped = true
		}
		if logf != nil {
			logf("synced system clock via SNTP (%s stratum=%d offset=%s rtt=%s stepped=%v)",
				res.Server, res.Stratum, res.Offset.Round(time.Millisecond), res.RTT.Round(time.Millisecond), stepped)
		}
		return res, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no SNTP servers configured")
	}
	return SNTPResult{}, lastErr
}

// StartSNTPLoop periodically synchronizes the host clock in the background until ctx is canceled.
func StartSNTPLoop(ctx context.Context, servers []string, interval time.Duration, logf func(string, ...any)) {
	if interval <= 0 {
		interval = 30 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := SyncClockOnce(ctx, servers, logf); err != nil && logf != nil {
					logf("warn: periodic SNTP sync failed: %v", err)
				}
			}
		}
	}()
}
