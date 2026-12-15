package desktop

import (
	"errors"
	"fmt"
)

// CardWindow turns the app's one window into the launch card of a
// shortcut and back: a program opened from the desktop shows how far it
// is in a card at the bottom right of the screen while the window itself
// stays out of the way.
type CardWindow interface {
	// Card shows the window as a card of width by height pixels at the
	// bottom right of the screen, above other windows, without taking the
	// focus. Called again, it takes the new size.
	Card(width, height int) error
	// Uncard puts the window back as it was before Card, or shows it.
	Uncard(show bool) error
}

// LaunchCard shows the window as a launch card of width by height
// pixels; the page calls it again when the card's height changes.
func (a *App) LaunchCard(width, height int) error {
	if err := a.native(); err != nil {
		return err
	}
	if a.card == nil {
		return errors.New("launch cards are not supported on this platform")
	}
	if width < 200 || width > 800 || height < 60 || height > 900 {
		return fmt.Errorf("invalid launch card size %dx%d", width, height)
	}
	return a.card.Card(width, height)
}

// EndLaunchCard ends the launch card: the window goes back to how it was,
// or shows when show is true, as for "Show in PVM Desktop".
func (a *App) EndLaunchCard(show bool) error {
	if err := a.native(); err != nil {
		return err
	}
	if a.card == nil {
		return errors.New("launch cards are not supported on this platform")
	}
	return a.card.Uncard(show)
}
