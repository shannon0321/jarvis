package todo

import "sort"

// ChatMajority is the todo most of a chat's agents (but self) work for, when it has at least twice the agents of the
// next one; "" when none does (a tie, or too close: an agent there may well be on either).
func ChatMajority(agents map[[2]string]string, self [2]string) string {
	count := map[string]int{}
	for key, id := range agents {
		if key != self {
			count[id]++
		}
	}
	ids := make([]string, 0, len(count))
	for id := range count {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return count[ids[i]] > count[ids[j]] || count[ids[i]] == count[ids[j]] && ids[i] < ids[j]
	})
	if len(ids) == 0 || len(ids) > 1 && count[ids[0]] < 2*count[ids[1]] {
		return ""
	}
	return ids[0]
}
