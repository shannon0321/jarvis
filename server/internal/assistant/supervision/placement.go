package supervision

import (
	"cmp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PlacementNode is a machine's admitted supervision capability and its local directory candidates.
type PlacementNode struct {
	ID, Alias, Home, Workbench string
	Eligible                   bool
	Repositories               []string
}

// WorkerPlace is a worker's machine and canonical source directory.
type WorkerPlace struct {
	Machine, Directory string
	Primary            bool
}

type PlacementInput struct {
	Machine, Directory string
	Controller         string
	Nodes              []PlacementNode
	Workers            []WorkerPlace
}

type Placement struct {
	Machine, Directory string
	FromWorker         bool
}

// ResolveSupervisorPlacement selects a machine and directory from verified placement facts.
func ResolveSupervisorPlacement(in PlacementInput) Placement {
	if in.Machine != "" && in.Directory != "" {
		return Placement{Machine: in.Machine, Directory: in.Directory}
	}
	nodes := make(map[string]PlacementNode, len(in.Nodes))
	for _, node := range in.Nodes {
		nodes[node.ID] = node
	}
	byMachine := make(map[string][]WorkerPlace)
	for _, worker := range in.Workers {
		if worker.Machine != "" {
			byMachine[worker.Machine] = append(byMachine[worker.Machine], worker)
		}
	}
	machine := in.Machine
	if machine == "" {
		machine = supervisorMachine(in.Controller, nodes, byMachine)
	}
	if in.Directory != "" {
		return Placement{Machine: machine, Directory: in.Directory}
	}
	node := nodes[machine]
	workers := byMachine[machine]
	if dir := workerDirectory(workers, node.Home); dir != "" {
		return Placement{Machine: machine, Directory: dir, FromWorker: true}
	}
	if dir := firstDirectory(node.Repositories); dir != "" {
		return Placement{Machine: machine, Directory: dir}
	}
	return Placement{Machine: machine, Directory: cmp.Or(absoluteDirectory(node.Workbench), absoluteDirectory(node.Home))}
}

func supervisorMachine(controller string, nodes map[string]PlacementNode, workers map[string][]WorkerPlace) string {
	if len(workers) == 1 {
		for machine := range workers {
			if nodes[machine].Eligible {
				return machine
			}
		}
	}
	if nodes[controller].Eligible {
		return controller
	}
	candidates := make([]string, 0, len(nodes))
	for id, node := range nodes {
		if node.Eligible {
			candidates = append(candidates, id)
		}
	}
	slices.SortFunc(candidates, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(workers[b]), len(workers[a])), cmp.Compare(a, b))
	})
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

func firstDirectory(paths []string) string {
	for _, dir := range paths {
		if clean := absoluteDirectory(dir); clean != "" {
			return clean
		}
	}
	return ""
}

func absoluteDirectory(dir string) string {
	if proto.NodeAbs(dir) {
		return proto.NodeClean(dir)
	}
	return ""
}

type directoryScore struct {
	path    string
	workers int
	primary bool
}

func workerDirectory(workers []WorkerPlace, home string) string {
	counts := make(map[string]directoryScore)
	var dirs []string
	for _, worker := range workers {
		dir := absoluteDirectory(worker.Directory)
		if dir == "" {
			continue
		}
		key := proto.NodeKey(dir)
		score, seen := counts[key]
		if !seen {
			dirs = append(dirs, dir)
			score.path = dir
		}
		score.workers++
		score.primary = score.primary || worker.Primary
		counts[key] = score
	}
	if len(dirs) == 0 {
		return ""
	}
	if len(dirs) == 1 {
		return dirs[0]
	}
	if ancestor := meaningfulAncestor(dirs, home); ancestor != "" {
		return ancestor
	}
	slices.SortFunc(dirs, func(a, b string) int {
		scoreA, scoreB := counts[proto.NodeKey(a)], counts[proto.NodeKey(b)]
		if scoreA.primary != scoreB.primary {
			if scoreA.primary {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(scoreB.workers, scoreA.workers), cmp.Compare(proto.NodeKey(a), proto.NodeKey(b)))
	})
	return dirs[0]
}

func meaningfulAncestor(dirs []string, home string) string {
	home = absoluteDirectory(home)
	for candidate := dirs[0]; ; candidate = proto.NodeJoin(candidate, "..") {
		parent := proto.NodeJoin(candidate, "..")
		if parent == candidate || proto.NodeJoin(parent, "..") == parent {
			return ""
		}
		containsAll := true
		for _, dir := range dirs[1:] {
			if !containsDirectory(candidate, dir) {
				containsAll = false
				break
			}
		}
		if !containsAll {
			continue
		}
		if home != "" && containsDirectory(candidate, home) {
			if proto.NodeKey(candidate) != proto.NodeKey(home) || !slices.ContainsFunc(dirs, func(dir string) bool {
				return proto.NodeKey(dir) == proto.NodeKey(home)
			}) {
				return ""
			}
		}
		return candidate
	}
}

func containsDirectory(parent, child string) bool {
	key := proto.NodeKey(parent)
	path := proto.NodeKey(child)
	separator := "/"
	if proto.WindowsPath(parent) {
		separator = `\`
	}
	return path == key || strings.HasPrefix(path, strings.TrimSuffix(key, separator)+separator)
}
