package imessage

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// scripted is a Mac's node answering each method with fixed JSON, recording the params it was asked with.
type scripted struct {
	mu      sync.Mutex
	answers map[string]string
	calls   []string
}

func (s *scripted) call(_ context.Context, method string, params, out any) error {
	raw, _ := json.Marshal(params)
	s.mu.Lock()
	s.calls = append(s.calls, method+" "+string(raw))
	answer := s.answers[method]
	s.mu.Unlock()
	if method == "connector.list" {
		answer = `{"connectors":[{"id":"imessage","status":"ok"}]}`
	}
	return json.Unmarshal([]byte(answer), out)
}

func personaRemote(t *testing.T, answers map[string]string) (*Remote, *scripted) {
	t.Helper()
	n := &scripted{answers: answers}
	c := NewRemote(Config{Machine: "m1"}, "示例 Mac", n.call)
	c.Zone = func() *time.Location { return time.UTC }
	c.Check(context.Background())
	return c, n
}

const zhangJSON = `{"handle":"+15550100","name":"张三"}`

func chatsPage(now time.Time) string {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	return `{"chats":[
 {"id":"imessage-000000000001","name":"张三","members":[` + zhangJSON + `],"services":["iMessage"],"last":"` + at(time.Minute) + `","preview":"示例：验证码 123456 别告诉别人","unread":2},
 {"id":"imessage-000000000002","name":"周末徒步","group":true,"members":[` + zhangJSON + `],"services":["iMessage"],"last":"` + at(time.Hour) + `","preview":"张三：我也去","unread":1},
 {"id":"imessage-000000000003","name":"Alice Example","members":[{"handle":"alice@example.com","name":"Alice Example"}],"services":["iMessage"],"last":"` + at(2*time.Hour) + `","preview":"好的","from_me":true},
 {"id":"imessage-000000000004","name":"李四","members":[{"handle":"+15550101","name":"李四"}],"services":["SMS"],"last":"` + at(3*time.Hour) + `","preview":"收到"},
 {"id":"imessage-000000000005","name":"王五","members":[{"handle":"+15550103","name":"王五"}],"services":["SMS"],"last":"` + at(10*24*time.Hour) + `","preview":"很久以前","unread":1}]}`
}

const olderPage = `{"chat":{"id":"imessage-000000000001","name":"张三","members":[],"services":[],"last":"2026-10-30T08:00:00Z"},"messages":[
 {"id":"20","at":"2026-10-30T07:58:00Z","kind":"message","from_me":true,"text":"在吗"},
 {"id":"21","at":"2026-10-30T07:59:00Z","kind":"message","sender":` + zhangJSON + `,"text":"示例：验证码 123456 别告诉别人"}]}`
