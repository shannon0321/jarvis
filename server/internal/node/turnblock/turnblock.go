// Package turnblock puts together the block a message to an assistant conversation carries ahead of its text from the
// manager's assistant.context answer (the node's assistant_context.go asks for it and confirms its receipts).
package turnblock

import "strings"

// Join is the block of one message: the compaction recovery, the one-off rule notice, Main's board of open work and
// the view errors, in that order, one after another on lines of their own; "" when none of them says anything.
func Join(recovery, ruleNotice, board, viewErrors string) string {
	var parts []string
	for _, part := range []string{recovery, ruleNotice, board, viewErrors} {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n")
}
