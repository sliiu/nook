package main

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"pixel-control-center/app"
)

// stageManager coordinates synchronized full-screen transparent click-through
// panels across all connected displays for any scene-supplied stage HTML.
type stageManager struct {
	mu      sync.Mutex
	gen     uint64
	windows []*mygo.Window
	timer   *time.Timer
	release func()
	escReg  bool
}

func (s *stageManager) Active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.windows) > 0
}

func (s *stageManager) Close() {
	s.mu.Lock()
	wins, esc, rel := s.detachLocked()
	s.mu.Unlock()
	cleanupStage(wins, esc, rel)
}

func (s *stageManager) stopIfGen(gen uint64) {
	s.mu.Lock()
	if s.gen != gen || len(s.windows) == 0 {
		s.mu.Unlock()
		return
	}
	wins, esc, rel := s.detachLocked()
	s.mu.Unlock()
	cleanupStage(wins, esc, rel)
}

func (s *stageManager) detachLocked() ([]*mygo.Window, bool, func()) {
	s.gen++
	wins := s.windows
	s.windows = nil
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	esc := s.escReg
	s.escReg = false
	rel := s.release
	s.release = nil
	return wins, esc, rel
}

func cleanupStage(wins []*mygo.Window, esc bool, release func()) {
	if esc {
		mygo.GlobalShortcut.Unregister("Escape")
	}
	for _, w := range wins {
		if w != nil && !w.IsDestroyed() {
			w.Destroy()
		}
	}
	if release != nil {
		release()
	}
}

func (s *stageManager) Open(req app.StageRequest) error {
	if hostMedia == nil {
		return fmt.Errorf("media server not initialized")
	}
	s.Close()
	hideFlyout()

	displays := mygo.Screen.Displays()
	if len(displays) == 0 {
		prim := mygo.Screen.PrimaryDisplay()
		if prim.Bounds.Width > 0 && prim.Bounds.Height > 0 {
			displays = []mygo.Display{prim}
		}
	}
	if len(displays) == 0 {
		return fmt.Errorf("no displays available")
	}

	sort.SliceStable(displays, func(i, j int) bool {
		if displays[i].Bounds.X != displays[j].Bounds.X {
			return displays[i].Bounds.X < displays[j].Bounds.X
		}
		return displays[i].Bounds.Y < displays[j].Bounds.Y
	})

	cursor := mygo.Screen.CursorScreenPoint()
	nearest := mygo.Screen.DisplayNearestPoint(cursor)
	heroIdx := -1
	for i, d := range displays {
		if d.ID == nearest.ID && d.Bounds.Width > 0 && d.Bounds.Height > 0 {
			heroIdx = i
			break
		}
	}
	if heroIdx < 0 {
		for i, d := range displays {
			if d.Primary {
				heroIdx = i
				break
			}
		}
	}
	if heroIdx < 0 {
		heroIdx = 0
	}

	baseStageURL, release, err := hostMedia.RegisterStage(req.HTML)
	if err != nil {
		return err
	}

	created := make([]*mygo.Window, 0, len(displays))
	for i, d := range displays {
		if d.Bounds.Width <= 0 || d.Bounds.Height <= 0 {
			continue
		}
		bounds := d.Bounds
		dockInset := (bounds.Y + bounds.Height) - (d.WorkArea.Y + d.WorkArea.Height)
		if dockInset < 0 {
			dockInset = 0
		} else if dockInset > 240 {
			dockInset = 240
		}
		topInset := d.WorkArea.Y - bounds.Y
		if topInset < 0 {
			topInset = 0
		} else if topInset > 96 {
			topInset = 96
		}

		q := url.Values{}
		if i == heroIdx {
			q.Set("hero", "1")
		} else {
			q.Set("hero", "0")
		}
		if req.ZeroUnixMs > 0 {
			q.Set("zero", strconv.FormatInt(req.ZeroUnixMs, 10))
		}
		q.Set("dock", strconv.Itoa(dockInset))
		q.Set("top", strconv.Itoa(topInset))

		w := mygo.NewWindow(mygo.WindowOptions{
			Title:          req.Title,
			URL:            baseStageURL + "?" + q.Encode(),
			X:              bounds.X,
			Y:              bounds.Y,
			Width:          bounds.Width,
			Height:         bounds.Height,
			UseContentSize: true,
			Hidden:         true,
			Frameless:      true,
			DisableResize:  true,
			DisableMove:    true,
			DisableShadow:  true,
			AlwaysOnTop:    true,
			Transparent:    true,
			SkipTaskbar:    true,
			Panel:          true,
			Page: mygo.PageOptions{
				BackgroundThrottling: mygo.ThrottlingOff,
				Autoplay:             mygo.AutoplayAllow,
			},
		})
		w.SetBounds(bounds)
		w.SetAlwaysOnTop(true)
		w.SetVisibleOnAllWorkspaces(true)
		w.SetIgnoreMouseEvents(true)

		win := w
		reveal := func() {
			if win != nil && !win.IsDestroyed() {
				win.SetBounds(bounds)
				win.SetIgnoreMouseEvents(true)
				win.ShowInactive()
			}
		}
		win.OnReadyToShow(reveal)
		time.AfterFunc(420*time.Millisecond, reveal)
		created = append(created, win)
	}

	if len(created) == 0 {
		release()
		return fmt.Errorf("failed to create stage windows")
	}

	escRegistered := false
	if !mygo.GlobalShortcut.IsRegistered("Escape") {
		if err := mygo.GlobalShortcut.Register("Escape", func() {
			s.Close()
		}); err == nil {
			escRegistered = true
		}
	}

	lifetime := time.Duration(req.DurationMs) * time.Millisecond
	if req.ZeroUnixMs > 0 {
		if untilZero := time.Until(time.UnixMilli(req.ZeroUnixMs)); untilZero > 0 && untilZero < 30*time.Second {
			lifetime += untilZero
		}
	}

	s.mu.Lock()
	s.gen++
	gen := s.gen
	s.windows = created
	s.escReg = escRegistered
	s.release = release
	s.timer = time.AfterFunc(lifetime, func() {
		s.stopIfGen(gen)
	})
	s.mu.Unlock()
	return nil
}
