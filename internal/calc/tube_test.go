package calc

import (
	"math"
	"testing"
	"time"
)

// Reference values here are geometry worked by hand (V = π r² L), not domain
// team reference data.
// VERIFY: replace or extend with domain-team reference cases.
func TestTubeTransit(t *testing.T) {
	tests := []struct {
		name          string
		lengthM, bore float64
		flowLpm       float64
		wantVolL      float64
		want          time.Duration
	}{
		// π × 3.175² × 4200 / 1000 = 133.0107 L; / 2 L/min = 66.505 min
		{"plan example 4.2 km", 4200, 6.35, 2, 133.0107, 3990321 * time.Millisecond},
		// π × 2² × 1000 / 1000 = 12.566 L; / 1 L/min = 12.566 min
		{"4 mm bore 1 km", 1000, 4, 1, 12.5664, 753982 * time.Millisecond},
		// π × 0.5² × 100 / 1000 = 0.0785 L; / 0.5 L/min = 0.157 min
		{"short thin tube", 100, 1, 0.5, 0.0785, 9425 * time.Millisecond},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if v := TubeVolumeL(tc.lengthM, tc.bore); math.Abs(v-tc.wantVolL) > 1e-3 {
				t.Errorf("volume = %.4f L, want %.4f", v, tc.wantVolL)
			}
			got, err := TubeTransit(tc.lengthM, tc.bore, tc.flowLpm)
			if err != nil {
				t.Fatal(err)
			}
			if d := got - tc.want; d < -time.Second || d > time.Second {
				t.Errorf("transit = %v, want %v ±1s", got, tc.want)
			}
		})
	}
}

func TestTubeTransitRejectsBadInput(t *testing.T) {
	for _, in := range [][3]float64{{0, 6, 2}, {100, 0, 2}, {100, 6, 0}, {-1, 6, 2}, {100, 6, math.NaN()}} {
		if _, err := TubeTransit(in[0], in[1], in[2]); err == nil {
			t.Errorf("TubeTransit%v: want error", in)
		}
	}
}

func TestRestartPurge(t *testing.T) {
	tests := []struct {
		transit, want time.Duration
	}{
		{0, 0},
		{100 * time.Second, 125 * time.Second},
		{3990321 * time.Millisecond, 4988 * time.Second}, // 4987.9s rounded up
	}
	for _, tc := range tests {
		if got := RestartPurge(tc.transit); got != tc.want {
			t.Errorf("RestartPurge(%v) = %v, want %v", tc.transit, got, tc.want)
		}
	}
}
