package node

// expireRollouts advances the inventory to its next refresh.
func expireRollouts(home string, older bool) {
	codexRolloutIndex.Invalidate(home, older)
}
