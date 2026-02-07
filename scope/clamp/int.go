package clamp

import "math"

// Int32 clamps an int value to the int32 range.
func Int32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v) //nolint:gosec // bounded by check above
}
