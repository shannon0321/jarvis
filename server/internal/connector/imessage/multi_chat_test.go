package imessage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// multiChatFixture copies only the repository's synthetic databases before adding associations to the copy.
func multiChatFixture(t *testing.T) *Reader {
	t.Helper()
	home := t.TempDir()
	for _, name := range []string{
		filepath.Join("Library", "Messages", "chat.db"),
		filepath.Join("Library", "Application Support", "AddressBook", "Sources", "S1", "AddressBook-v22.abcddb"),
	} {
		src := filepath.Join("testdata", "home", name)
		dst := filepath.Join(home, name)
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reader{Home: home, SQLite: sqlite3WithJSON(t), Via: "ssh"}
	modifyMultiChatFixture(t, r, `
INSERT INTO chat_message_join(chat_id, message_id, message_date)
  SELECT 2, ROWID, date FROM message WHERE ROWID IN (3, 5, 6, 9);
INSERT INTO chat_message_join(chat_id, message_id, message_date)
  SELECT 3, ROWID, date FROM message WHERE ROWID = 9;
INSERT INTO chat(ROWID, guid, style, chat_identifier, service_name)
  VALUES (7, 'fixture-short-code', 45, '12345', 'iMessage');
INSERT INTO chat_message_join(chat_id, message_id, message_date)
  SELECT 7, ROWID, date FROM message WHERE ROWID = 22;
UPDATE message SET text = 'Example code 123456' WHERE ROWID = 3;
UPDATE message SET text = 'Reply code 654321' WHERE ROWID = 5;
UPDATE message SET text = 'shared needle old' WHERE ROWID = 7;
UPDATE message SET text = 'shared needle new' WHERE ROWID = 9;
`)
	return r
}

func modifyMultiChatFixture(t *testing.T, r *Reader, sql string) {
	t.Helper()
	if out, err := exec.Command(r.SQLite, r.chatDB(), sql).CombinedOutput(); err != nil {
		t.Fatalf("synthetic fixture setup: %v: %s", err, out)
	}
}

func messageIDs(messages []Message) []string {
	var ids []string
	for _, m := range messages {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestMultiChatMessagesPagesAndUnread(t *testing.T) {
	r := multiChatFixture(t)
	ctx := context.Background()
	a := convID("person:+15550100")
	b := convID("person:alice@example.com")
	want := []string{"1", "2", "3", "5", "6", "7", "8", "9"}
	full, err := r.Messages(ctx, a, 50, "", KeepContacts)
	if err != nil {
		t.Fatal(err)
	}
	if got := messageIDs(full.Messages); !reflect.DeepEqual(got, want) || full.More || full.Before != "" {
		t.Fatalf("full page = %v, more %v, before %q", got, full.More, full.Before)
	}
	if full.Messages[2].Text != "Example code 123456" || full.Messages[3].ReplyTo != "Example code 123456" ||
		len(full.Messages[4].Attachments) != 1 || full.Messages[4].Attachments[0].Name != "IMG_0001.HEIC" {
		t.Fatalf("message, reply or attachment changed: %+v", full.Messages[2:5])
	}
	other, err := r.Messages(ctx, b, 50, "", KeepAll)
	if err != nil || !reflect.DeepEqual(messageIDs(other.Messages), []string{"10", "11", "12", "9"}) {
		t.Fatalf("distinct conversation = %+v, %v", other, err)
	}

	for _, limit := range []int{1, 3, 8} {
		t.Run(fmt.Sprintf("limit-%d", limit), func(t *testing.T) {
			var got []string
			before := ""
			for n := 0; n < 12; n++ {
				page, err := r.Messages(ctx, a, limit, before, KeepContacts)
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Messages) == 0 || len(page.Messages) > limit {
					t.Fatalf("page has %d messages for limit %d", len(page.Messages), limit)
				}
				got = append(messageIDs(page.Messages), got...)
				if page.More != (len(got) < len(want)) {
					t.Fatalf("more = %v after %v", page.More, got)
				}
				if !page.More {
					if page.Before != "" {
						t.Fatalf("terminal page has cursor %q", page.Before)
					}
					break
				}
				if page.Before == "" || page.Before == before {
					t.Fatalf("cursor did not advance: %+v", page)
				}
				before = page.Before
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("paged messages = %v, want %v", got, want)
			}
		})
	}
	chats, err := r.Chats(ctx, 50, "", KeepAll)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, chat := range chats.Chats {
		counts[chat.ID] = chat.Unread
	}
	if counts[a] != 1 || counts[b] != 1 {
		t.Fatalf("unread counts by conversation = %v, want 1 in each", counts)
	}
}

func TestMultiChatMessagesEqualTimestampCursor(t *testing.T) {
	r := multiChatFixture(t)
	// Distinct messages in both chats share one timestamp, including messages joined to both chats.
	modifyMultiChatFixture(t, r, `
UPDATE message SET date = (SELECT date FROM message WHERE ROWID = 9)
  WHERE ROWID IN (1, 2, 3, 5, 6, 7, 8, 9);
UPDATE chat_message_join SET message_date = (SELECT date FROM message WHERE ROWID = message_id)
  WHERE message_id IN (1, 2, 3, 5, 6, 7, 8, 9);`)
	ctx := context.Background()
	conversation := convID("person:+15550100")
	at := (time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC).Unix() - appleEpoch) * 1e9
	tests := []struct {
		limit int
		pages [][]string
	}{
		{1, [][]string{{"9"}, {"8"}, {"7"}, {"6"}, {"5"}, {"3"}, {"2"}, {"1"}}},
		{3, [][]string{{"7", "8", "9"}, {"3", "5", "6"}, {"1", "2"}}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("limit-%d", tt.limit), func(t *testing.T) {
			before := ""
			for i, want := range tt.pages {
				page, err := r.Messages(ctx, conversation, tt.limit, before, KeepContacts)
				if err != nil {
					t.Fatal(err)
				}
				if got := messageIDs(page.Messages); !reflect.DeepEqual(got, want) {
					t.Fatalf("page %d = %v, want %v", i, got, want)
				}
				more := i+1 < len(tt.pages)
				cursor := ""
				if more {
					cursor = fmt.Sprintf("%d.%s", at, want[0])
				}
				if page.More != more || page.Before != cursor {
					t.Fatalf("page %d: more %v, cursor %q; want %v, %q", i, page.More, page.Before, more, cursor)
				}
				before = page.Before
			}
		})
	}
	// A saved date.ROWID cursor remains valid after restarting the reader, with ROWID breaking ties.
	restarted := &Reader{Home: r.Home, SQLite: r.SQLite, Via: r.Via}
	legacy := fmt.Sprintf("%d.6", at)
	page, err := restarted.Messages(ctx, conversation, 3, legacy, KeepContacts)
	if err != nil || !reflect.DeepEqual(messageIDs(page.Messages), []string{"2", "3", "5"}) ||
		!page.More || page.Before != fmt.Sprintf("%d.2", at) {
		t.Fatalf("legacy cursor %s = %+v, %v", legacy, page, err)
	}
}

func TestMultiChatAssociationLimitDoesNotAdvance(t *testing.T) {
	r := multiChatFixture(t)
	// Each extra association has a synthetic chat. The boundary exceeds the maximum by one or more.
	modifyMultiChatFixture(t, r, fmt.Sprintf(`
WITH RECURSIVE n(i) AS (VALUES(10000) UNION ALL SELECT i + 1 FROM n WHERE i < %d)
INSERT INTO chat(ROWID, guid, style, chat_identifier, service_name)
  SELECT i, printf('fixture-%%d', i), 45, '+15550100', 'SMS' FROM n;
INSERT INTO chat_message_join(chat_id, message_id, message_date)
  SELECT c.ROWID, m.ROWID, m.date FROM chat c CROSS JOIN message m
	  WHERE c.ROWID >= 10000 AND m.ROWID = 9;`, 10000+maxHistoryChats))
	history, err := r.Messages(context.Background(), convID("person:+15550100"), 1, "", KeepAll)
	if !errors.Is(err, ErrTooManyAssociations) || history.Before != "" || history.More || len(history.Messages) != 0 {
		t.Fatalf("history over chat limit = %+v, %v", history, err)
	}
}
