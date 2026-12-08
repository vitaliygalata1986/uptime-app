package monitor

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"

	"uptime-app/backend/internal/store"
)

const (
	maxConcurrentChecks = 16
	checkTimeout        = 5 * time.Second
	schedulerTick       = 250 * time.Millisecond
)

var pollHTTP = &http.Client{
	Timeout: checkTimeout,
	Transport: &http.Transport{
		DialContext:            dialPublicHTTP,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 32 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// RunPolling runs the monitor scheduler until canceled and waits for active workers to exit.
func RunPolling(ctx context.Context, repository *store.Store) {
	ticker := time.NewTicker(schedulerTick)
	defer ticker.Stop()
	slots := make(chan struct{}, maxConcurrentChecks)
	starts := make(map[string][2]time.Time)
	lastSweep := time.Now()
	var workers sync.WaitGroup
	defer workers.Wait()

	workers.Go(func() { cleanAvailability(ctx, repository) })
	for ctx.Err() == nil {
		now := time.Now()
		if now.Sub(lastSweep) >= time.Minute {
			for host, attempts := range starts {
				if now.Sub(attempts[1]) >= time.Second {
					delete(starts, host)
				}
			}
			lastSweep = now
		}
		free := cap(slots) - len(slots)
		if free > 0 {
			claimCtx, cancel := context.WithTimeout(ctx, time.Second)
			jobs, err := repository.ClaimMonitorChecks(claimCtx, free)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Error("claim monitor checks", "error", err)
			}
			for _, job := range jobs {
				target, err := url.Parse(job.URL)
				supported := err == nil && isFaviconURL(target)
				startedAt := time.Now().UTC()
				allowed := supported && recordHostStart(starts, target, startedAt)

				slots <- struct{}{}
				workers.Go(func() {
					defer func() { <-slots }()
					result := store.MonitorCheckResult{StartedAt: startedAt}
					switch {
					case !supported:
						result.Status, result.Reason = "blocked", "unsupported_port"
					case allowed:
						result = checkHTTP(ctx, pollHTTP, target, startedAt)
						slog.Debug("monitor checked", "id", job.ID, "status", result.Status,
							"schedule_delay", startedAt.Sub(job.NextCheckAt))
					}
					if ctx.Err() != nil {
						return
					}
					saveCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
					defer cancel()
					if err := repository.CompleteMonitorCheck(saveCtx, job, result); err != nil {
						slog.Error("save monitor check", "id", job.ID, "error", err)
					}
				})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func recordHostStart(starts map[string][2]time.Time, target *url.URL, now time.Time) bool {
	host := strings.TrimSuffix(strings.ToLower(target.Hostname()), ".")
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}
	attempts := starts[host]
	if now.Sub(attempts[0]) < time.Second {
		return false
	}
	starts[host] = [2]time.Time{attempts[1], now}
	return true
}

func checkHTTP(ctx context.Context, client *http.Client, target *url.URL, startedAt time.Time) store.MonitorCheckResult {
	result := store.MonitorCheckResult{StartedAt: startedAt, Status: "down", Reason: "network"}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return result
	}
	response, err := client.Do(request)
	if err != nil {
		var netErr net.Error
		switch {
		case errors.Is(err, errNonPublicAddress):
			result.Status, result.Reason = "blocked", "non_public_address"
		case errors.As(err, &netErr) && netErr.Timeout():
			result.Reason = "timeout"
		}
		return result
	}
	_ = response.Body.Close()
	result.HTTPStatus = &response.StatusCode
	result.Reason = ""
	if response.StatusCode == http.StatusOK {
		result.Status = "up"
	}
	return result
}

func cleanAvailability(ctx context.Context, repository *store.Store) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		now := time.Now().UTC()
		for _, period := range []string{"24h", "30d"} {
			window := availabilityWindow(period, now)
			for ctx.Err() == nil {
				batchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				deleted, err := repository.DeleteExpiredAvailability(batchCtx, window)
				cancel()
				if err != nil && ctx.Err() == nil {
					slog.Error("clean monitor history", "period", period, "error", err)
				}
				if err != nil || deleted < 1000 {
					break
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
