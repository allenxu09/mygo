//go:build darwin && !ios

package darwin

import (
	"testing"

	"github.com/egoist/mygo/internal/platform"
)

// The core reaches a window's input region through the interface alone.
var _ platform.InputRegionWindow = (*window)(nil)

func TestInputRegionEligible(t *testing.T) {
	cases := []struct {
		name                                         string
		closed, ignoreMouse, hasRegion, visible, min bool
		want                                         bool
	}{
		{"visible with region", false, false, true, true, false, true},
		{"hidden", false, false, true, false, false, false},
		{"minimized", false, false, true, true, true, false},
		{"ignore mouse", false, true, true, true, false, false},
		{"no region", false, false, false, true, false, false},
		{"closed", true, false, true, true, false, false},
	}
	for _, tc := range cases {
		if got := inputRegionEligible(tc.closed, tc.ignoreMouse, tc.hasRegion, tc.visible, tc.min); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
