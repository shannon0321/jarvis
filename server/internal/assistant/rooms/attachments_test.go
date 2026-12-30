package rooms_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func postFiles(t *testing.T, s *roomstest.Side, room, text string, data []byte) string {
	t.Helper()
	id := roomstest.ID("line_")
	payload := assistantwire.RoomSay{ID: id, Text: text, Attachments: []assistantwire.RoomFile{{Name: "notes.txt", Data: data}}}
	path := "/api/v1/rooms/" + room + "/attachments"
	status, _, raw := s.Route(http.MethodPost, path, payload)
	if status != http.StatusOK || !bytes.Contains(raw, []byte(`"size":`)) || bytes.Contains(raw, []byte(`"data":`)) {
		t.Fatalf("post %d: %.300s", status, raw)
	}
	return id
}

func fetchFile(t *testing.T, s *roomstest.Side, room, id string, want []byte) {
	t.Helper()
	status, _, raw := s.Route(http.MethodGet, "/api/v1/rooms/"+room+"/lines/"+id+"/attachments/0", nil)
	if want == nil && status != http.StatusNotFound || want != nil && (status != http.StatusOK || !bytes.Equal(raw, want)) {
		t.Fatalf("%s: fetch %d, %d bytes, want %d", s.Name, status, len(raw), len(want))
	}
}

func TestRoomAttachmentsAcrossGroup(t *testing.T) {
	p := five(t)
	data := []byte("only in this group")
	id := postFiles(t, p.dan, p.group, "@Otto check", data)
	p.n.Sync()
	fetchFile(t, p.alice, p.group, id, nil)
	p.n.Advance(6 * time.Second)
	p.n.Sync()
	for _, s := range p.all() {
		fetchFile(t, s, p.group, id, data)
	}
	fetchFile(t, p.dan, p.links[p.dan], id, nil)
	turns := p.carol.Turns(p.group)
	call := turns[len(turns)-1].Call
	if call.ID != id || call.Files == nil {
		t.Fatal("no attachment reference on the call")
	}
	files, err := p.carol.Domain.Files(t.Context(), *call.Files)
	if err != nil || len(files) != 1 || !bytes.Equal(files[0].Data, data) {
		t.Fatal("the addressed assistant never got the line")
	}
	p.carol.Leave(p.group)
	status, _, _ := p.carol.Route("GET", "/api/v1/rooms/"+p.group+"/lines/"+id+"/attachments/0", nil)
	if status == 200 {
		t.Fatal("left the group but kept access")
	}
}

func TestRoomAttachmentsAcrossPair(t *testing.T) {
	n, alice, bob, room := pair(t)
	data := []byte("the file alone")
	id := postFiles(t, bob, room, "", data)
	n.Advance(6 * time.Second)
	n.Sync()
	alice.Start()
	fetchFile(t, alice, room, id, data)
	old := len(n.Wire)
	n.Tamper = func(answer bool, msg *assistantwire.RoomSync) {
		if !answer && msg.Me != nil {
			msg.Me.Attachments = false
		}
	}
	bob.Start()
	n.Sync()
	second := postFiles(t, alice, room, "still readable", data)
	n.Advance(6 * time.Second)
	n.Sync()
	fetchFile(t, bob, room, second, nil)
	if !strings.Contains(string(bob.Lines(room)[2].Body), "still readable") || strings.Contains(strings.Join(n.Wire[old:], ""), base64.StdEncoding.EncodeToString(data)) {
		t.Fatal("legacy peer lost the caption or received data")
	}
}

func TestRoomAttachmentValidationAndWithdrawal(t *testing.T) {
	n, alice, bob, room := pair(t)
	path := "/api/v1/rooms/" + room
	if !row(t, alice, room).Attachments {
		t.Fatal("uploads not advertised")
	}
	post := func(want int, files ...assistantwire.RoomFile) assistantwire.RoomLineView {
		t.Helper()
		status, _, raw := alice.Route("POST", path+"/attachments", assistantwire.RoomSay{ID: roomstest.ID("line_"), Attachments: files})
		var got assistantwire.RoomLineView
		if status != want || want == 200 && json.Unmarshal(raw, &got) != nil {
			t.Fatalf("upload %d want %d: %.128s", status, want, raw)
		}
		return got
	}
	for _, name := range []string{"", "..", "../notes", "a\\b", "a\r\nb", "C:foo", "x\u202ey"} {
		post(400, assistantwire.RoomFile{Name: name, Data: []byte("x")})
	}
	post(400)
	post(400, assistantwire.RoomFile{Name: "bad.png", Data: []byte("\x89PNG\r\n\x1a\n")})
	post(413, make([]assistantwire.RoomFile, 21)...)
	post(413, assistantwire.RoomFile{Name: "large.bin", Data: make([]byte, assistantwire.RoomAttachmentBytes+1)})
	hidden := post(200, assistantwire.RoomFile{Name: "readme.txt", Data: []byte("password=keep-this-private")})
	if hidden.Held != assistantwire.RoomHeldSecret {
		t.Fatalf("secret file: %+v", hidden)
	}
	line := post(200, assistantwire.RoomFile{Name: "x.png", Data: []byte("<html>active</html>")})
	if !bytes.Contains(line.Body, []byte("application/octet-stream")) {
		t.Fatalf("active content: %s", line.Body)
	}
	status, _, _ := alice.Route("POST", path+"/lines/"+line.ID, assistantwire.RoomLineDo{Do: assistantwire.RoomTakeBack})
	if status != 200 {
		t.Fatal(status)
	}
	fetchFile(t, alice, room, line.ID, nil)
	n.Advance(6 * time.Second)
	n.Sync()
	if got := len(bob.Lines(room)); got != 1 {
		t.Fatalf("held or withdrawn attachments crossed: %d", got)
	}
}

func TestRoomAttachmentBudgetCoversTheWholeExchange(t *testing.T) {
	n, alice, bob, room := pair(t)
	id := postFiles(t, bob, room, "first", []byte("one"))
	n.Advance(6 * time.Second)
	n.Tamper = func(answer bool, msg *assistantwire.RoomSync) {
		if !answer {
			msg.Rooms = append(msg.Rooms, assistantwire.RoomFrame{ID: roomstest.ID("room_"), Lines: []assistantwire.RoomLine{{
				ID: roomstest.ID("line_"), Kind: "said", Body: json.RawMessage(`{"text":"second"}`), Attachments: []assistantwire.RoomFile{{Name: "more.txt", Data: []byte("two")}},
			}}})
		}
	}
	if _, err := bob.Exchange(room); err == nil {
		t.Fatal("accepted two attached lines in separate frames")
	}
	fetchFile(t, alice, room, id, nil)
	n.Tamper = nil
	n.Sync()
	fetchFile(t, alice, room, id, []byte("one"))
}

// Unknown fields count against the original limit even beside a real file.
func TestRoomAttachmentSyncBodyBudget(t *testing.T) {
	n, alice, bob, room := pair(t)
	line := forged(roomstest.ID("line_"), "said", row(t, bob, room).Me, 0, text("files"))
	key := keyOf(t, n, bob, room)
	encode := func(data []byte, pad int) string {
		t.Helper()
		line.Attachments = []assistantwire.RoomFile{{Name: "first.bin", Data: data[:3]}, {Name: "second.bin", Data: data[3:]}}
		raw, err := json.Marshal(struct {
			assistantwire.RoomSync
			Pad string `json:"pad"`
		}{assistantwire.RoomSync{V: 1, Key: key, Rooms: frame(room, line)}, strings.Repeat("x", pad)})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	small := []byte("abcdef")
	pad := (1 << 20) - (len(encode(small, 0)) - base64.StdEncoding.EncodedLen(len(small)))
	full := encode(make([]byte, assistantwire.RoomAttachmentBytes), pad)
	for name, body := range map[string]string{"regular": encode(small, pad+1), "total": full + " "} {
		if status, code, _ := alice.Call(room, body); status != http.StatusRequestEntityTooLarge || code != "payload_too_large" {
			t.Errorf("over %s limit: %d %s", name, status, code)
		}
	}
	fetchFile(t, alice, room, line.ID, nil)
	if status, code, _ := alice.Call(room, full); status != http.StatusOK {
		t.Fatalf("at both limits: %d %s", status, code)
	}
	fetchFile(t, alice, room, line.ID, make([]byte, 3))
}
