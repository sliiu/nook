package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxStageHTMLBytes    = 1 << 20 // 1 MiB max stage HTML per request
	defaultStageDuration = 60 * time.Second
	maxStageDuration     = 180 * time.Second
	defaultCutoff        = 55 * time.Second
	maxCutoff            = 5 * time.Minute
	maxSchedules         = 16
)

// StageRequest describes a scene-supplied full-screen transparent overlay stage.
type StageRequest struct {
	HTML       string `json:"html"`
	Title      string `json:"title,omitempty"`
	ZeroUnixMs int64  `json:"zeroUnixMs,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// StageSchedule registers a one-shot local wall-clock trigger for a full-screen
// stage without catching up after sleep past FireAtMs + CutoffMs.
type StageSchedule struct {
	ID        string       `json:"id"`
	FireAtMs  int64        `json:"fireAtMs"`
	CutoffMs  int64        `json:"cutoffMs,omitempty"`
	Stage     StageRequest `json:"stage"`
	AssetURLs []string     `json:"assetUrls,omitempty"`
}

// StageStatus reports whether a full-screen stage is currently open.
type StageStatus struct {
	Active bool `json:"active"`
}

// StageDriver opens or closes synchronized full-screen stage windows across displays.
type StageDriver interface {
	Open(req StageRequest) error
	Close()
	Active() bool
}

// AssetCache prefetches https:// media assets into local storage and returns a
// local loopback URL once cached (or the remote URL while still downloading).
type AssetCache interface {
	CacheAsset(rawURL string) (string, error)
}

type storedSchedule struct {
	StageSchedule
	Fired bool `json:"fired,omitempty"`
}

type scheduleFile struct {
	Schedules []storedSchedule `json:"schedules"`
}

// AttachStage wires the generic full-screen stage driver, asset cache, and
// persistent schedule path into Control.
func AttachStage(c *Control, stage StageDriver, cache AssetCache, schedulePath string) {
	if c == nil {
		return
	}
	loaded := loadSchedules(schedulePath)
	nowMs := time.Now().UnixMilli()
	reset := false
	for i := range loaded {
		// If the system clock is before FireAtMs on startup (e.g. clock rolled
		// back for testing), re-arm the one-shot schedule automatically.
		if loaded[i].Fired && loaded[i].FireAtMs > 0 && nowMs < loaded[i].FireAtMs {
			loaded[i].Fired = false
			reset = true
		}
	}
	if reset && schedulePath != "" {
		_ = saveSchedules(schedulePath, loaded)
	}
	c.mu.Lock()
	c.stage = stage
	c.assetCache = cache
	c.schedulePath = schedulePath
	c.schedules = loaded
	c.mu.Unlock()

	// Prefetch any assets declared by pending schedules so they are ready offline.
	if cache != nil {
		for _, s := range loaded {
			if s.Fired || (s.FireAtMs+effectiveCutoffMs(s.CutoffMs)) < nowMs {
				continue
			}
			for _, u := range s.AssetURLs {
				_, _ = cache.CacheAsset(u)
			}
		}
	}
}

func effectiveCutoffMs(ms int64) int64 {
	if ms <= 0 {
		return defaultCutoff.Milliseconds()
	}
	if ms > maxCutoff.Milliseconds() {
		return maxCutoff.Milliseconds()
	}
	return ms
}

func normalizeStageRequest(req StageRequest) (StageRequest, error) {
	if strings.TrimSpace(req.HTML) == "" {
		return StageRequest{}, errors.New("stage html is empty")
	}
	if len(req.HTML) > maxStageHTMLBytes {
		return StageRequest{}, fmt.Errorf("stage html exceeds %d bytes", maxStageHTMLBytes)
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		req.Title = "Nook Stage"
	}
	if req.DurationMs <= 0 {
		req.DurationMs = defaultStageDuration.Milliseconds()
	} else if req.DurationMs > maxStageDuration.Milliseconds() {
		req.DurationMs = maxStageDuration.Milliseconds()
	}
	return req, nil
}

// ShouldFireSchedule reports whether a one-shot schedule should fire at now.
// It strictly fires inside [FireAtMs, FireAtMs+CutoffMs) and never catches up
// after sleep past the cutoff.
func ShouldFireSchedule(now time.Time, fireAtMs, cutoffMs int64, fired bool) bool {
	if fired || fireAtMs <= 0 {
		return false
	}
	nowMs := now.UnixMilli()
	return nowMs >= fireAtMs && nowMs < fireAtMs+effectiveCutoffMs(cutoffMs)
}

// OpenStage opens a synchronized full-screen stage across connected displays.
func (c *Control) OpenStage(req StageRequest) (StageStatus, error) {
	clean, err := normalizeStageRequest(req)
	if err != nil {
		return StageStatus{}, err
	}
	c.mu.Lock()
	stage := c.stage
	c.mu.Unlock()
	if stage == nil {
		return StageStatus{}, errors.New("stage driver unavailable")
	}
	if err := stage.Open(clean); err != nil {
		return StageStatus{}, err
	}
	return StageStatus{Active: stage.Active()}, nil
}

// CloseStage closes any active full-screen stage windows.
func (c *Control) CloseStage() {
	c.mu.Lock()
	stage := c.stage
	c.mu.Unlock()
	if stage != nil {
		stage.Close()
	}
}

// StageStatus reports whether a full-screen stage is currently active.
func (c *Control) StageStatus() StageStatus {
	c.mu.Lock()
	stage := c.stage
	c.mu.Unlock()
	if stage == nil {
		return StageStatus{}
	}
	return StageStatus{Active: stage.Active()}
}

// ScheduleStage registers or updates a persistent one-shot stage schedule and
// prefetches any declared AssetURLs in the background.
func (c *Control) ScheduleStage(s StageSchedule) error {
	s.ID = strings.TrimSpace(s.ID)
	if s.ID == "" || len(s.ID) > 64 {
		return errors.New("schedule id must be 1..64 characters")
	}
	if s.FireAtMs <= 0 {
		return errors.New("fireAtMs must be positive")
	}
	cleanStage, err := normalizeStageRequest(s.Stage)
	if err != nil {
		return err
	}
	s.Stage = cleanStage
	s.CutoffMs = effectiveCutoffMs(s.CutoffMs)

	c.mu.Lock()
	cache := c.assetCache
	path := c.schedulePath
	updated := false
	for i := range c.schedules {
		if c.schedules[i].ID == s.ID {
			fired := c.schedules[i].Fired && c.schedules[i].FireAtMs == s.FireAtMs
			c.schedules[i] = storedSchedule{StageSchedule: s, Fired: fired}
			updated = true
			break
		}
	}
	if !updated {
		if len(c.schedules) >= maxSchedules {
			c.schedules = c.schedules[1:]
		}
		c.schedules = append(c.schedules, storedSchedule{StageSchedule: s})
	}
	snapshot := append([]storedSchedule(nil), c.schedules...)
	c.mu.Unlock()

	if path != "" {
		_ = saveSchedules(path, snapshot)
	}
	if cache != nil {
		for _, u := range s.AssetURLs {
			_, _ = cache.CacheAsset(u)
		}
	}
	return nil
}

// CancelStageSchedule removes a previously scheduled stage by ID.
func (c *Control) CancelStageSchedule(id string) error {
	id = strings.TrimSpace(id)
	c.mu.Lock()
	path := c.schedulePath
	kept := c.schedules[:0]
	for _, item := range c.schedules {
		if item.ID != id {
			kept = append(kept, item)
		}
	}
	c.schedules = kept
	snapshot := append([]storedSchedule(nil), c.schedules...)
	c.mu.Unlock()
	if path != "" {
		_ = saveSchedules(path, snapshot)
	}
	return nil
}

// CacheAsset prefetches an https:// media asset and returns a local loopback
// URL once cached, or the original URL immediately while downloading.
func (c *Control) CacheAsset(rawURL string) (string, error) {
	c.mu.Lock()
	cache := c.assetCache
	c.mu.Unlock()
	if cache == nil {
		return "", errors.New("asset cache unavailable")
	}
	return cache.CacheAsset(rawURL)
}

func (c *Control) checkStageSchedules(now time.Time) {
	c.mu.Lock()
	stage := c.stage
	path := c.schedulePath
	if stage == nil || len(c.schedules) == 0 {
		c.mu.Unlock()
		return
	}
	var toFire *StageRequest
	changed := false
	nowMs := now.UnixMilli()
	for i := range c.schedules {
		if c.schedules[i].Fired && c.schedules[i].FireAtMs > 0 && nowMs < c.schedules[i].FireAtMs {
			c.schedules[i].Fired = false
			changed = true
		}
		if ShouldFireSchedule(now, c.schedules[i].FireAtMs, c.schedules[i].CutoffMs, c.schedules[i].Fired) {
			c.schedules[i].Fired = true
			req := c.schedules[i].Stage
			toFire = &req
			changed = true
			break
		}
	}
	var snapshot []storedSchedule
	if changed && path != "" {
		snapshot = append([]storedSchedule(nil), c.schedules...)
	}
	c.mu.Unlock()

	if changed && path != "" {
		_ = saveSchedules(path, snapshot)
	}
	if toFire != nil {
		_ = stage.Open(*toFire)
	}
}

func loadSchedules(path string) []storedSchedule {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var f scheduleFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}
	return f.Schedules
}

func saveSchedules(path string, list []storedSchedule) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(scheduleFile{Schedules: list}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
