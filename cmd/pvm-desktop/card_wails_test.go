//go:build desktop && !windows

package main

import "testing"

func TestCardPlacement(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		wx, wy, sw, sh, w, h int
		wantX, wantY         int
	}{
		{"primary", 100, 80, 1920, 1080, 380, 160, 1920 - 380 - 12, 1080 - 160 - 12},
		{"right monitor", 2200, 100, 1920, 1080, 380, 160, 1920 + 1920 - 380 - 12, 1080 - 160 - 12},
		{"left monitor", -1500, 100, 1920, 1080, 380, 160, -380 - 12, 1080 - 160 - 12},
	} {
		x, y := cardPlacement(tc.wx, tc.wy, tc.sw, tc.sh, tc.w, tc.h, 12)
		if x != tc.wantX || y != tc.wantY {
			t.Errorf("%s: got (%d, %d), want (%d, %d)", tc.name, x, y, tc.wantX, tc.wantY)
		}
	}
}
