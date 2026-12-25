package assistant

import (
	"context"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// A todo a task opens (task_plan, startAgent) gets a clean deterministic title right away (cleanTodoTitle), stripping
// agent-directed scaffolding (thinking keywords, timestamps, handoff brackets, go-ahead prefixes) with zero model calls.

const maxTodoTitle = 20 // characters, in Chinese; todoTitleMax for the user's language

// todoTitleMax is how many characters a todo title in the user's language may have.
func todoTitleMax(locale string) int {
	if l := i18n.Lang(locale); i18n.Valid(l) && l != i18n.ZhHans {
		return 40
	}
	return maxTodoTitle
}

var (
	// Words that tune the agent's thinking, at the start of a prompt (Claude Code's ultrathink and the like).
	todoTitleKeyword = lazyre.New(`(?i)^/?(?:ultrathink|ultracode|ultraplan|megathink|think\s+(?:very\s+)?hard(?:er)?|think\s+deeply|think\s+harder)\b[\s,，、:：;；.。!！-]*`)
	// Where the request comes from and when: "the owner's feedback of 11-05 19:47," / "the message of 11/05 19:47:" (in Chinese). A date needs a time
	// or what came then after it, so a version number ("fix the crash in 3.2") is not taken for one.
	todoTitleStamp = lazyre.New(`^[^\s，,:：]{0,8}\s*\d{1,4}[-/.月]\d{1,2}日?(?:\s*\d{1,2}:\d{2}(?::\d{2})?\s*(?:的)?(?:反馈|消息|要求|需求|留言)?|\s*(?:的)?(?:反馈|消息|要求|需求|留言))[\s,，、:：;；]*`)
	// A note on who hands the work over, in brackets: "secretary hands out work (the owner allowed it…):" or "[hand out work]" (in Chinese, full-width brackets).
	todoTitleBracket = lazyre.New(`^[^\s（(【\[]{0,8}\s*(?:（[^）]*）|\([^)]*\)|【[^】]*】|\[[^\]]*\])[\s,，、:：;；]*`)
	// Permission the agent is given, which says nothing about the work.
	todoTitleGrant = lazyre.New(`^(?:已(?:经)?(?:获)?授权|授权)(?:过)?(?:，|,)?(?:直接|可以|你)?(?:开工|动手|开始|执行|做)?[\s,，、:：;；!！。]*`)
	// The bare go-ahead before a colon: "just do it:", "start now:" (in Chinese).
	todoTitleGo = lazyre.New(`^(?:直接|就|马上|立刻)(?:做|开工|动手|开始|执行|改)\s*[:：]\s*`)
)

// cleanTodoTitle is s (a task's prompt, or a title made from it) on one line without what it opens with for the
// agent (keywords, where and when it was asked, who handed it over, the go-ahead), cut to max characters; "" when
// nothing is left.
func cleanTodoTitle(s string, max int) string {
	s = strings.TrimSpace(contextBlock.ReplaceAllString(s, " "))
	s = strings.Join(strings.Fields(cleanTitleNoise(s)), " ")
	for {
		before := s
		for _, re := range []*lazyre.Regexp{todoTitleKeyword, todoTitleStamp, todoTitleBracket, todoTitleGrant, todoTitleGo} {
			if loc := re.FindStringIndex(s); loc != nil && loc[1] > 0 {
				s = strings.TrimSpace(s[loc[1]:])
			}
		}
		if s == before {
			break
		}
	}
	s = strings.Trim(s, "，。,.：:；;、 ")
	return strings.Trim(cutTitle(s, max), "，。,.：:；;、 ")
}

// cutTitle is s cut to max characters, never inside a joined emoji (👨‍👩‍👧‍👦 is kept whole or dropped) or before a
// combining mark.
func cutTitle(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	n := max
	for n > 0 && (r[n] == '\u200d' || r[n-1] == '\u200d' || r[n] == '\ufe0f' || unicode.Is(unicode.Mn, r[n]) ||
		(r[n] >= 0x1f3fb && r[n] <= 0x1f3ff)) {
		n--
	}
	return strings.TrimSpace(string(r[:n]))
}

// taskTitle is the deterministic title a todo for a task with this prompt gets: given (the assistant's own) stays whole
// when it is a real title, however long (the screen cuts it); one that opens with scaffolding is cleaned synchronously,
// and a title made from the prompt is cut to the language's length.
func (s *Service) taskTitle(ctx context.Context, given, prompt string) string {
	max := todoTitleMax(s.hello(ctx).Locale)
	given = strings.TrimSpace(given)
	if given != "" && !hasPromptOpening(given) {
		return given
	}
	title := cleanTodoTitle(given, max)
	if title == "" || given == "" {
		title = cleanTodoTitle(prompt, max)
	}
	if title == "" {
		title = cutRunes(oneLine(given+" "+prompt), max)
	}
	return title
}

// hasPromptOpening: title opens with something cleanTodoTitle takes off.
func hasPromptOpening(title string) bool {
	return cleanTodoTitle(title, 1<<20) != strings.Trim(oneLine(title), "，。,.：:；;、 ")
}
