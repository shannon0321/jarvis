package nodeproto

// SegmentDispatch lets a manager reserve an attempt, dispatch it once and
// reconcile its outcome on the same node after either process is replaced.
const SegmentDispatch = "segment_dispatch_v1"

// SegmentNativeInput binds application to the granted physical session and
// attempt. Nodes with SegmentDispatch alone cannot make that guarantee.
const SegmentNativeInput = "segment_native_input_v1"

func init() { Announced = append(Announced, SegmentDispatch, SegmentNativeInput) }
