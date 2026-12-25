package node

import "github.com/shannon0321/jarvis/server/internal/procinfo"

func parentPID(pid int) (int, error) { return procinfo.Parent(pid) }
func procStartMark(pid int) string   { return procinfo.StartMark(pid) }

var lineage, strictDescendant, assistantIn = procinfo.Lineage, procinfo.StrictDescendant, procinfo.OwnerInLineage
