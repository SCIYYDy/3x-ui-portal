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
		20.1,
		21,
		1.25,
		1.01,
		2.55,
		19.99,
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
