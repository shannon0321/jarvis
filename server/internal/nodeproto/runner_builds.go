package nodeproto

// RunnerBuilds: node.info carries the node's installed build and runner generations (proto.RunnerBuilds), and the
// node sends EventRunnerBuilds with them whenever they change. The manager tells a runner behind the hub's build only
// from a node that announces it.
const RunnerBuilds = "runner_builds_v1"

// EventRunnerBuilds carries a proto.RunnerBuilds.
const EventRunnerBuilds = "node.runners"

func init() { Announced = append(Announced, RunnerBuilds) }
