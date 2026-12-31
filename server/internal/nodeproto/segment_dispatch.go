package nodeproto

// SegmentDispatch lets a manager reserve an attempt, dispatch it once and
// reconcile its outcome on the same node after either process is replaced.
const SegmentDispatch = "segment_dispatch_v1"

func init() { Announced = append(Announced, SegmentDispatch) }
