//go:build desktop && !windows

package main

import (
	"context"
	"errors"
	"sync"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/huangzheng2016/pvm/internal/desktop"
)

// wailsCard turns the window into a launch card through the Wails window
// API: it saves the placement, shrinks the window to the bottom right of
// its screen above other windows, and puts it back on Uncard.
type wailsCard struct {
	mu                               sync.Mutex
	on                               bool
	x, y, width, height              int
	minimised, maximised, fullscreen bool
	minWidth, minHeight              int
}

var _ desktop.CardWindow = (*wailsCard)(nil)

func (c *wailsCard) Card(width, height int) error {
	ctx := window.Load()
	if ctx == nil {
		return errors.New("the PVM Desktop window is not ready")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.on {
		c.x, c.y = runtime.WindowGetPosition(*ctx)
		c.width, c.height = runtime.WindowGetSize(*ctx)
		c.minimised = runtime.WindowIsMinimised(*ctx)
		c.maximised = runtime.WindowIsMaximised(*ctx)
		c.fullscreen = runtime.WindowIsFullscreen(*ctx)
		runtime.WindowSetMinSize(*ctx, 1, 1)
		if c.fullscreen {
			runtime.WindowUnfullscreen(*ctx)
		}
		if c.maximised {
			runtime.WindowUnmaximise(*ctx)
		}
		c.on = true
	}
	x, y := c.cardPosition(*ctx, width, height)
	runtime.WindowSetSize(*ctx, width, height)
	runtime.WindowSetPosition(*ctx, x, y)
	runtime.WindowSetAlwaysOnTop(*ctx, true)
	if c.minimised {
		runtime.WindowUnminimise(*ctx)
	}
	runtime.WindowShow(*ctx)
	return nil
}

func (c *wailsCard) cardPosition(ctx context.Context, width, height int) (int, int) {
	sw, sh := 1440, 900
	if screens, err := runtime.ScreenGetAll(ctx); err == nil {
		var chosen *runtime.Screen
		for i := range screens {
			if screens[i].IsCurrent {
				chosen = &screens[i]
				break
			}
			if chosen == nil || screens[i].IsPrimary {
				chosen = &screens[i]
			}
		}
		if chosen != nil && chosen.Size.Width > 0 && chosen.Size.Height > 0 {
			sw, sh = chosen.Size.Width, chosen.Size.Height
		}
	}
	return cardPlacement(c.x, c.y, sw, sh, width, height, 12)
}

// cardPlacement places a width by height card at the bottom right of the
// screen holding (wx, wy). Wails reports screen sizes without origins, so
// the origin is estimated in multiples of that screen's size.
func cardPlacement(wx, wy, sw, sh, width, height, margin int) (int, int) {
	origin := func(pos, size int) int {
		switch {
		case size <= 0:
			return 0
		case pos < 0:
			return -((-pos + size - 1) / size) * size
		default:
			return (pos / size) * size
		}
	}
	ox, oy := origin(wx, sw), origin(wy, sh)
	return ox + sw - width - margin, oy + sh - height - margin
}

func (c *wailsCard) Uncard(show bool) error {
	ctx := window.Load()
	if ctx == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.on {
		if show {
			runtime.WindowUnminimise(*ctx)
			runtime.WindowShow(*ctx)
		}
		return nil
	}
	c.on = false
	runtime.WindowSetAlwaysOnTop(*ctx, false)
	// Wails clamps a window to its new minimum size at once; hidden, that
	// does not flash a full-size window before the restore.
	runtime.WindowHide(*ctx)
	runtime.WindowSetMinSize(*ctx, c.minWidth, c.minHeight)
	runtime.WindowSetSize(*ctx, c.width, c.height)
	runtime.WindowSetPosition(*ctx, c.x, c.y)
	switch {
	case show:
		runtime.WindowUnminimise(*ctx)
		runtime.WindowShow(*ctx)
		if c.fullscreen {
			runtime.WindowFullscreen(*ctx)
		} else if c.maximised {
			runtime.WindowMaximise(*ctx)
		}
	case c.minimised:
		runtime.WindowMinimise(*ctx)
	default:
		runtime.WindowShow(*ctx)
	}
	return nil
}
