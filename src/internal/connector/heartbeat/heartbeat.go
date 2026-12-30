// Package heartbeat sends periodic connector liveness reports to the center.
package heartbeat

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/center"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/problem"
	"github.com/original-coding/feedstock/src/internal/connector/requestid"
)

// Client is the center call used by the scheduler.
type Client interface {
	Heartbeat(ctx context.Context, body any, requestID string) (*center.Response, error)
}

// Scheduler sends an immediate heartbeat and then one per configured interval.
type Scheduler struct {
	client   Client
	config   *config.Config
	logger   *slog.Logger
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	inFlight atomic.Bool
}

// NewScheduler builds a heartbeat scheduler.
func NewScheduler(client Client, cfg *config.Config, logger *slog.Logger) *Scheduler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{client: client, config: cfg, logger: logger}
}

// Start begins heartbeats. The returned stop function is idempotent.
func (s *Scheduler) Start(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.sendOnce(ctx)
		ticker := time.NewTicker(time.Duration(s.config.HeartbeatIntervalMS) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sendOnce(ctx)
			}
		}
	}()
	return s.Stop
}

// Stop cancels the scheduler and waits for the loop to exit.
func (s *Scheduler) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

func (s *Scheduler) sendOnce(ctx context.Context) {
	if !s.inFlight.CompareAndSwap(false, true) {
		return
	}
	defer s.inFlight.Store(false)
	requestID := requestid.Generate()
	capacity, used := diskStats(s.config.StorageDir)
	body := map[string]any{
		"schema_version":      "1",
		"fetch_url":           strings.TrimRight(s.config.PublicFetchOrigin, "/") + "/v1/files/content",
		"software_version":    s.config.SoftwareVersion,
		"disk_capacity_bytes": capacity,
		"disk_used_bytes":     used,
	}
	response, err := s.client.Heartbeat(ctx, body, requestID)
	if err != nil {
		code := ""
		var unavailableErr *center.UnavailableError
		if errors.As(err, &unavailableErr) {
			code = unavailableErr.Code
		}
		s.logger.Warn("heartbeat failed", "request_id", requestID, "error_code", code)
		return
	}
	if response.Status < 200 || response.Status > 299 {
		mapped := problem.FromCenter(response.Status, response.Body, "heartbeat")
		s.logger.Warn("heartbeat rejected by center", "request_id", requestID, "status", response.Status, "code", mapped.Code)
	}
}
