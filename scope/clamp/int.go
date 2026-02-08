package clamp

import "math"

// Int32 clamps an int value to the int32 range.
func Int32(v int) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v) //nolint:gosec // bounded by check above
}

// Uint32 clamps an int value to the uint32 range.
func Uint32(v int) uint32 {
	if v < 0 {
		return 0
	}
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v) // bounded by checks above
}
