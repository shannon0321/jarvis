package agy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAPicturesSizeIsWhatARequestCarries(t *testing.T) {
	t.Parallel()
	inline := agyMedia{Mime: "image/png", Data: base64.StdEncoding.EncodeToString(make([]byte, 3000))}
	if got := inline.size(Ref{}); got != 3000 {
		t.Fatalf("inline picture size = %d", got)
	}
	root := t.TempDir()
	conversation := "0b0c0d0e-0000-4000-8000-000000000001"
	brain := filepath.Join(root, "brain", conversation)
	if err := os.MkdirAll(brain, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brain, "shot.png"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	source := Ref{Root: root, Conversation: conversation}
	if got := (agyMedia{Mime: "image/png", URI: "shot.png"}).size(source); got != 4096 {
		t.Fatalf("relative picture size = %d", got)
	}
	if got := (agyMedia{Mime: "image/png", URI: filepath.Join(brain, "shot.png")}).size(Ref{}); got != 4096 {
		t.Fatalf("absolute picture size = %d", got)
	}
	if got := (agyMedia{Mime: "image/png", URI: "../escape.png"}).size(source); got != 0 {
		t.Fatalf("a name outside the brain was read: %d", got)
	}
}

func TestUserUploadsHaveOneProjectionAndReadableMediaLinks(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	r := New(Dependencies{Clock: testClock{}})
	file := agyTestFile(t, ref.Root, ref.Conversation, "")
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	photo := proto.Image{Mime: "image/jpeg", Data: base64.StdEncoding.EncodeToString(buf.Bytes())}
	ids := []string{"00000001", "00000002", "00000003"}
	next := func() string { id := ids[0]; ids = ids[1:]; return id }
	for i, photos := range [][]proto.Image{{photo}, {photo, photo}} {
		paths, err := harness.SaveImages(ref.Root, testClock{}.Now(), next, photos)
		if err != nil || len(paths) != len(photos) {
			t.Fatalf("saved %d of %d: %v", len(paths), len(photos), err)
		}
		var media []agyMedia
		for j := range paths {
			name := "uploaded_media_" + strconv.Itoa(1700000000000+i*2+j) + ".jpg"
			// The exported URI uses the CLI's default root. Only the managed brain holds the bytes.
			media = append(media, agyMedia{Mime: "image/jpeg", URI: filepath.Join(ref.Root, "default", "brain", ref.Conversation, ".user_uploaded", name)})
			writeFixture(t, ref, filepath.Join(".user_uploaded", name), buf.String())
		}
		text := harness.WithAttachedImages("See this.", paths)
		line, err := json.Marshal(map[string]any{"type": "USER_INPUT", "step_index": i, "content": "<USER_REQUEST>" + text + "</USER_REQUEST>", "media": media})
		if err != nil {
			t.Fatal(err)
		}
		appendFixture(t, file, string(line)+"\n")
		h := readFixture(t, r, ref)
		items, _, _ := h.After(i)
		if len(items) != 1 || items[0].Text != text || len(h.Items()) != i+1 {
			t.Fatalf("input %d: got %d live items and %d in history", i, len(items), len(h.Items()))
		}
		for j := range paths {
			id := strings.TrimSuffix(items[0].ID, "#0") + "#media" + strconv.Itoa(j)
			item, err := h.Item(id)
			if err != nil || item.ID != id || item.Seq != i+1 || item.Kind != "image" || item.Image == nil || !item.Image.Lazy {
				t.Fatalf("legacy item %s: %v", id, err)
			}
			img, err := h.Image(id)
			if err != nil || img.Mime != "image/jpeg" || img.Data != photo.Data {
				t.Fatalf("legacy image %s: %v", id, err)
			}
		}
	}
}

func TestNativeUploadResolvesInItsOwnBrain(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	const name = "uploaded_media_1700000000000.jpg"
	upload := writeFixture(t, ref, filepath.Join(".user_uploaded", name), "\xff\xd8\xff")
	line, err := json.Marshal(map[string]any{"type": "USER_INPUT", "step_index": 0, "content": "Native only",
		"media": []agyMedia{{Mime: "image/jpeg", URI: "file:///default/brain/" + agyTestID + "/.user_uploaded/" + name}}})
	if err != nil {
		t.Fatal(err)
	}
	agyTestFile(t, ref.Root, ref.Conversation, string(line)+"\n")
	h := readFixture(t, New(Dependencies{Clock: testClock{}}), ref)
	if len(h.items) != 1 || !strings.Contains(h.items[0].Text, upload) {
		t.Fatalf("native path missing: %+v", h.items)
	}
}

// The CLI spells its default data root in every picture it exports, also when Persona runs it on a store of its own:
// the folder it names does not exist there. The picture is in the conversation the reader reads.
func TestAToolsPictureOpensFromTheStoreItsConversationIsReadFrom(t *testing.T) {
	t.Parallel()
	ref := Ref{t.TempDir(), agyTestID}
	spelled := "/home/user/.gemini/antigravity-cli/brain/" + agyTestID + "/"
	picture := "\x89PNG\r\n\x1a\n" + strings.Repeat("p", 40)
	for _, name := range []string{"media_1f.png", "media_2f.png", "step_3_media_0.png", "左侧栏.png"} {
		writeFixture(t, ref, filepath.Join(".tempmediaStorage", name), picture+name)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, []byte(picture), 0o600); err != nil {
		t.Fatal(err)
	}
	shots := []struct{ read, uri, holds string }{
		{"/tmp/shots/1-proposals.png", spelled + ".tempmediaStorage/media_1f.png", picture + "media_1f.png"},
		{"/tmp/shots/左侧栏-深色.png", spelled + ".tempmediaStorage/media_2f.png", picture + "media_2f.png"},
		{"/tmp/shots/older.png", "file://" + spelled + ".tempmediaStorage/step_3_media_0.png", picture + "step_3_media_0.png"},
		{"/tmp/shots/左侧栏.png", "file://" + spelled + ".tempmediaStorage/%E5%B7%A6%E4%BE%A7%E6%A0%8F.png", picture + "左侧栏.png"},
		{"/tmp/shots/左侧栏.png", spelled + ".tempmediaStorage/左侧栏.png", picture + "左侧栏.png"},
		{outside, outside, picture},
		{"/tmp/shots/cleaned.png", spelled + ".tempmediaStorage/cleaned.png", ""},
	}
	var calls []map[string]any
	var results strings.Builder
	for i, shot := range shots {
		calls = append(calls, map[string]any{"name": "read_file", "args": map[string]string{"Path": shot.read}})
		line, err := json.Marshal(map[string]any{"step_index": i + 2, "type": "GENERIC", "status": "DONE", "created_at": stamp,
			"content": "Showing binary file of type image/png", "media": []agyMedia{{Mime: "image/png", URI: shot.uri}}})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&results, "%s\n", line)
	}
	planner, err := json.Marshal(map[string]any{"step_index": 1, "type": "PLANNER_RESPONSE", "status": "DONE", "created_at": stamp, "tool_calls": calls})
	if err != nil {
		t.Fatal(err)
	}
	agyTestFile(t, ref.Root, ref.Conversation, agyParseLine(0, "USER_INPUT", "DONE", stamp, "Look at these")+string(planner)+"\n"+results.String())
	h := readFixture(t, New(Dependencies{Clock: testClock{}}), ref)
	read := map[string]string{} // the file each call read
	at := 0
	for _, item := range h.Items() {
		if item.Kind == proto.KindToolUse {
			var input struct {
				Path string `json:"file_path"`
			}
			if err := json.Unmarshal(item.ToolInput, &input); err != nil {
				t.Fatal(err)
			}
			read[item.ToolUseID] = input.Path
		}
		if item.Kind != proto.KindImage {
			continue
		}
		shot := shots[at]
		at++
		if read[item.ToolUseID] != shot.read || item.Image == nil || !item.Image.Lazy || item.Image.Size != len(shot.holds) {
			t.Errorf("%s: shown as the picture of %q, %+v; want %d bytes", shot.uri, read[item.ToolUseID], item.Image, len(shot.holds))
		}
		got, err := h.Image(item.ID)
		if shot.holds == "" {
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("%s is gone, the app is told %v", shot.uri, err)
			}
			continue
		}
		if err != nil || got.Mime != "image/png" || got.Data != base64.StdEncoding.EncodeToString([]byte(shot.holds)) {
			t.Errorf("%s: %+v, %v", shot.uri, got, err)
		}
	}
	if at != len(shots) {
		t.Fatalf("%d pictures shown of %d", at, len(shots))
	}
}
