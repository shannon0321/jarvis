package proto

// CloneTTFTMS returns a fresh copy of an optional TTFT measurement, or nil when absent.
func CloneTTFTMS(ms *int64) *int64 {
	if ms == nil {
		return nil
	}
	v := *ms
	return &v
}
