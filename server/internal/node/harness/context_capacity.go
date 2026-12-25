package harness

// SmallerCapacity returns the smaller positive limit, with zero representing no limit.
func SmallerCapacity(a, b int) int {
	if b > 0 && (a <= 0 || b < a) {
		return b
	}
	return a
}
