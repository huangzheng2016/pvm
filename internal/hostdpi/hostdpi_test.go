package hostdpi

import (
	"math"
	"testing"
)

func TestNormalizeScale(t *testing.T) {
	cases := []struct {
		in   float64
		want float64
	}{
		{0, 1},
		{-1, 1},
		{0.75, 1},
		{1.0, 1},
		{1.004, 1},
		{1.25, 1.25},
		{1.5, 1.5},
		{1.75, 1.75},
		{2.0, 2},
		{5.0, 1},
		{math.NaN(), 1},
		{math.Inf(1), 1},
	}
	for _, tc := range cases {
		if got := NormalizeScale(tc.in); got != tc.want {
			t.Errorf("NormalizeScale(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestGuestScale(t *testing.T) {
	cases := []struct {
		host      float64
		client    float64
		wantScale float64
		wantDPI   int
	}{
		{1, 1, 1, 96},
		{1.25, 1, 1.25, 120},
		{1.5, 1, 1.5, 144},
		{2.0, 1, 2, 192},
		{1.25, 1.25, 1, 96},
		{1.25, 2, 1, 60},
		{2.0, 1.25, 1.6, 154},
		{1.0, 1.5, 1, 64},
	}
	for _, tc := range cases {
		gotScale, gotDPI := GuestScale(tc.host, tc.client)
		if gotScale != tc.wantScale || gotDPI != tc.wantDPI {
			t.Errorf("GuestScale(%v, %v) = (%v, %d), want (%v, %d)",
				tc.host, tc.client, gotScale, gotDPI, tc.wantScale, tc.wantDPI)
		}
	}
}

func TestDisplayScale(t *testing.T) {
	got := DisplayScale()
	t.Logf("detected host DisplayScale = %v", got)
	if got < 1 || got > 4 {
		t.Fatalf("DisplayScale() = %v, want in [1, 4]", got)
	}
}
