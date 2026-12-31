package nodeproto

// UnattendedReadOnly makes session.start refuse a runner that cannot enforce
// read-only execution without interactive approval.
const UnattendedReadOnly = "unattended_read_only_v1"

func init() { Announced = append(Announced, UnattendedReadOnly) }
