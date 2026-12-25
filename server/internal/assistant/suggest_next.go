package assistant

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The strip over an empty composer displays Session.Suggestion supplied natively by a terminal runtime (such as
// Claude Code). Risky suggestions are marked fill-only so apps do not send them with one tap.

func decorateSuggestion(sess *proto.Session) {
	sess.SuggestionRisky = sess.Suggestion != "" && suggestionRisky(sess.Suggestion)
}

// suggestRiskyWords name an action others see or that cannot be undone. A native suggestion is plain text the owner
// would send as their own input, with no structured effect to read, so its words are all there is to hold it back.
var suggestRiskyWords = []string{"push", "deploy", "release", "merge", "send", "comment", "delete", "production",
	"部署", "发布", "上线", "合并", "合入", "发消息", "回复", "评论", "推送", "推到", "发版", "提审", // i18n-ignore: matched against what the agent suggested
	"发送", "删除", "购买", "付费", "续费", "充值", "生产"} // i18n-ignore: matched against what the agent suggested

// What makes a suggestion risky beyond suggestRiskyWords: a command, a path, a link, a secret-looking string.
var (
	suggestCommand = lazyre.New("(?i)`|(?:^|\\s|\\p{Han})(?:\\$|sudo|rm|git|npm|npx|pnpm|yarn|cargo|curl|wget|ssh|scp|kubectl|docker|helm|terraform|systemctl|bash|python3?|pip|brew|chmod|chown|mkfs|pkill|psql)\\s+\\S")
	suggestPath    = lazyre.New(`(?:^|[\s(])(?:~/|\./|\.\./|/[A-Za-z0-9._-]+/)|[A-Za-z]:\\|\b[\w.-]+/[\w.-]+\.[A-Za-z0-9]{1,6}\b`)
	suggestLink    = lazyre.New(`(?i)\b[a-z][a-z0-9+.-]*://|\bwww\.|\b[\w-]+\.(?:com|net|org|io|dev|app|cn|co)\b`)
	suggestToken   = lazyre.New(`(?i)\b(?:sk-|ghp_|gho_|github_pat_|xox[bpa]-|akia)[A-Za-z0-9_-]{8,}|[A-Za-z0-9+/_=-]{24,}`)
)

// suggestionRisky: the suggestion names a command, a path, a link, a secret-looking string or a risky action
// (suggestRiskyWords): the apps fill it in but do not send it with one tap.
func suggestionRisky(t string) bool {
	if lower := strings.ToLower(t); slices.ContainsFunc(suggestRiskyWords, func(w string) bool { return strings.Contains(lower, w) }) || suggestCommand.MatchString(t) || suggestPath.MatchString(t) || suggestLink.MatchString(t) {
		return true
	}
	for _, tok := range suggestToken.FindAllString(t, -1) {
		// a key's prefix, or a long run that mixes letters and digits
		if len(tok) < 24 || (strings.ContainsAny(tok, "0123456789") && strings.ContainsAny(strings.ToLower(tok), "abcdefghijklmnopqrstuvwxyz")) {
			return true
		}
	}
	return false
}
