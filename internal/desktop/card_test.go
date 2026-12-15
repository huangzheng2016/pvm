package desktop

import (
	"fmt"
	"reflect"
	"testing"
)

// fakeCard records what the page asked of the window.
type fakeCard struct{ calls []string }

func (c *fakeCard) Card(width, height int) error {
	c.calls = append(c.calls, fmt.Sprintf("card %dx%d", width, height))
	return nil
}

func (c *fakeCard) Uncard(show bool) error {
	if show {
		c.calls = append(c.calls, "uncard show")
	} else {
		c.calls = append(c.calls, "uncard")
	}
	return nil
}

func TestLaunchCard(t *testing.T) {
	f := newFixture(t)
	if err := f.app.LaunchCard(380, 150); err == nil {
		t.Error("a launch card without a card window was not refused")
	}
	c := &fakeCard{}
	f.app.card = c
	for _, size := range [][2]int{{0, 150}, {380, 0}, {2000, 150}, {380, 2000}} {
		if err := f.app.LaunchCard(size[0], size[1]); err == nil {
			t.Errorf("LaunchCard(%d, %d) was not refused", size[0], size[1])
		}
	}
	if err := f.app.LaunchCard(380, 150); err != nil {
		t.Fatal(err)
	}
	if err := f.app.LaunchCard(380, 210); err != nil {
		t.Fatal(err)
	}
	if err := f.app.EndLaunchCard(true); err != nil {
		t.Fatal(err)
	}
	if want := []string{"card 380x150", "card 380x210", "uncard show"}; !reflect.DeepEqual(c.calls, want) {
		t.Errorf("calls = %q, want %q", c.calls, want)
	}
}
