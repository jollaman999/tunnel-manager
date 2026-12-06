package main

import "testing"

// TestGCTuningLeavesWhatTheEnvironmentGivesAlone holds tuneGC to what it
// promises: GOGC given leaves the collector to the runtime, GOMEMLIMIT given
// keeps its limit under the percent set here, and an empty variable is one that
// was not given.
func TestGCTuningLeavesWhatTheEnvironmentGivesAlone(t *testing.T) {
	cases := []struct {
		name        string
		env         map[string]string
		wantPercent int
		wantLimit   int64
	}{
		{"nothing given", nil, gcPercent, gcMemoryLimit},
		{"empty variables", map[string]string{"GOGC": "", "GOMEMLIMIT": ""}, gcPercent, gcMemoryLimit},
		{"GOGC given", map[string]string{"GOGC": "100"}, 0, 0},
		{"GOGC off", map[string]string{"GOGC": "off"}, 0, 0},
		{"both given", map[string]string{"GOGC": "200", "GOMEMLIMIT": "256MiB"}, 0, 0},
		{"GOMEMLIMIT given", map[string]string{"GOMEMLIMIT": "256MiB"}, gcPercent, 0},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			percent, limit := gcTuning(func(key string) string {
				return c.env[key]
			})
			if percent != c.wantPercent || limit != c.wantLimit {
				t.Fatalf("gcTuning set percent %d and limit %d, want %d and %d",
					percent, limit, c.wantPercent, c.wantLimit)
			}
		})
	}
}
