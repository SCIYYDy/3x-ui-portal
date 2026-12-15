package model_test

import (
	"math"
	"testing"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func TestParseTrafficRateX10Boundaries(t *testing.T) {
	validCases := []struct {
		rate float64
		want int
	}{
		{1, 10},
		{1.0, 10},
		{1.2, 12},
		{1.8, 18},
		{4, 40},
		{11.2, 112},
		{19.9, 199},
		{20, 200},
		{20.0, 200},
	}
	for _, tc := range validCases {
		got, err := model.ParseTrafficRateX10(tc.rate)
		if err != nil {
			t.Errorf("ParseTrafficRateX10(%v) unexpected error: %v", tc.rate, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseTrafficRateX10(%v) = %d, want %d", tc.rate, got, tc.want)
		}
		if back := model.TrafficRateFromX10(got); math.Abs(back-tc.rate) > 1e-9 {
			t.Errorf("TrafficRateFromX10(%d) = %v, want %v", got, back, tc.rate)
		}
	}

	invalidCases := []float64{
		0,
		-1,
		-0.1,
		0.5,
		0.9,
		0.9999,
		0.99999999,
		20.00000001,
		20.0001,
		20.1,
		21,
		1.05,
		1.25,
		1.01,
		2.55,
		19.99,
		1e20,
		-1e20,
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
	}
	for _, rate := range invalidCases {
		if got, err := model.ParseTrafficRateX10(rate); err == nil {
			t.Errorf("ParseTrafficRateX10(%v) expected error, got %d", rate, got)
		}
	}
}

func TestChaosScaleTrafficBytesAndOverflowProtection(t *testing.T) {
	const TB int64 = 1024 * 1024 * 1024 * 1024
	const PB int64 = 1024 * TB

	// 500 TB * 20.0x = 10,000 TB (exact, no overflow)
	got500TB := model.ScaleTrafficBytes(500*TB, 200)
	want500TB := 500 * TB * 20
	if got500TB != want500TB {
		t.Fatalf("ScaleTrafficBytes(500TB, 200) = %d, want %d", got500TB, want500TB)
	}

	// 50 PB * 20.0x = 1000 PB (naive delta*200 overflows int64, must remain exact!)
	got50PB := model.ScaleTrafficBytes(50*PB, 200)
	want50PB := 50 * PB * 20
	if got50PB <= 0 || got50PB != want50PB {
		t.Fatalf("ScaleTrafficBytes(50PB, 200) = %d, want %d", got50PB, want50PB)
	}

	// Extreme saturation: math.MaxInt64/2 * 20.0x must saturate at math.MaxInt64 without wrapping negative
	gotSat := model.ScaleTrafficBytes(math.MaxInt64/2, 200)
	if gotSat != math.MaxInt64 {
		t.Fatalf("ScaleTrafficBytes(MaxInt64/2, 200) = %d, want MaxInt64", gotSat)
	}

	// Negative / zero delta -> 0
	if got := model.ScaleTrafficBytes(0, 200); got != 0 {
		t.Fatalf("expected 0 for zero delta, got %d", got)
	}
	if got := model.ScaleTrafficBytes(-100, 200); got != 0 {
		t.Fatalf("expected 0 for negative delta, got %d", got)
	}

	// Half-up rounding parity with (delta*rateX10 + 5) / 10 for small values
	for delta := int64(0); delta <= 100; delta++ {
		for rateX10 := 10; rateX10 <= 200; rateX10 += 7 {
			want := (delta*int64(rateX10) + 5) / 10
			got := model.ScaleTrafficBytes(delta, rateX10)
			if got != want {
				t.Fatalf("ScaleTrafficBytes(%d, %d) = %d, want %d", delta, rateX10, got, want)
			}
		}
	}

	// SaturatingAddInt64
	if got := model.SaturatingAddInt64(math.MaxInt64-10, 100); got != math.MaxInt64 {
		t.Fatalf("SaturatingAddInt64 overflowed: got %d", got)
	}
	if got := model.SaturatingAddInt64(-5, 10); got != 10 {
		t.Fatalf("SaturatingAddInt64(-5, 10) = %d, want 10", got)
	}

	// Plan.TrafficLimitBytes bounds
	if got := (model.Plan{TrafficLimitGB: math.NaN()}).TrafficLimitBytes(); got != 0 {
		t.Fatalf("expected 0 for NaN GB, got %d", got)
	}
	if got := (model.Plan{TrafficLimitGB: math.Inf(1)}).TrafficLimitBytes(); got != 0 {
		t.Fatalf("expected 0 for +Inf GB, got %d", got)
	}
	if got := (model.Plan{TrafficLimitGB: 1e12}).TrafficLimitBytes(); got != math.MaxInt64 {
		t.Fatalf("expected MaxInt64 saturation for huge GB, got %d", got)
	}
}
