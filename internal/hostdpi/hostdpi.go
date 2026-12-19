// Package hostdpi detects the host display scale so guest apps can render
// crisply at the host's DPI when the Xpra client is kept at 1:1.
package hostdpi

import "math"

// NormalizeScale clamps and rounds a display scale factor into [1, 4].
func NormalizeScale(s float64) float64 {
	if math.IsNaN(s) || math.IsInf(s, 0) || s < 1 || s > 4 {
		return 1
	}
	s = math.Round(s*1000) / 1000
	if math.Abs(s-1) < 0.01 {
		return 1
	}
	return s
}

// GuestScale computes the effective scale factor and Xft.dpi for guest apps
// given the host display scale and the Xpra client's --desktop-scaling value.
// When clientScale >= hostScale (opt-in client upscaling), scale stays 1 so
// Xpra's client scaling continues to lower the rendered pixel count.
func GuestScale(hostScale, clientScale float64) (scale float64, dpi int) {
	h := NormalizeScale(hostScale)
	c := clientScale
	if math.IsNaN(c) || math.IsInf(c, 0) || c < 1 {
		c = 1
	}
	raw := h / c
	dpi = int(math.Round(96 * raw))
	if dpi < 48 {
		dpi = 48
	}
	if dpi > 384 {
		dpi = 384
	}
	if raw <= 1.01 {
		return 1, dpi
	}
	return math.Round(raw*1000) / 1000, dpi
}
