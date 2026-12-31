package rooms

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The owner's routes and the colleague's call.

// The bounds of the routes' bodies.
const (
	smallBody = 8 << 10
	lineBody  = 64 << 10
)

var errBadRequest = errors.New("bad request")

func badRequest(err error) error { return fmt.Errorf("%w: %w", errBadRequest, err) }

// failures are the answers to the contract's codes.
var failures = map[string]struct {
	status int
	text   string
}{
	assistantwire.CodeRoomTaskConflict:     {http.StatusConflict, "http-status.conflict"},
	assistantwire.CodeRoomTasksUnavailable: {http.StatusConflict, "http-status.unavailable"},
	assistantwire.CodeRoomInvitation:       {http.StatusBadRequest, "assistant-rooms.invitation_unusable"},
	assistantwire.CodeRoomAddress:          {http.StatusBadRequest, "assistant-rooms.address_unreachable"},
	assistantwire.CodeRoomExpired:          {http.StatusGone, "assistant-rooms.expired"},
	assistantwire.CodeRoomTaken:            {http.StatusConflict, "assistant-rooms.taken"},
	assistantwire.CodeRoomUnreachable:      {http.StatusBadGateway, "assistant-rooms.unreachable"},
	assistantwire.CodeRoomConnected:        {http.StatusConflict, "assistant-rooms.connected"},
	assistantwire.CodeRoomKey:              {http.StatusForbidden, "assistant-rooms.key"},
	assistantwire.CodeRoomMode:             {http.StatusBadRequest, "assistant-rooms.bad_permission_mode"},
	assistantwire.CodeRoomModePending:      {http.StatusConflict, "assistant-rooms.permission_mode_pending"},
	assistantwire.CodeRoomClosed:           {http.StatusConflict, "assistant-rooms.closed"},
	assistantwire.CodeRoomUnknown:          {http.StatusNotFound, "assistant-rooms.unknown"},
	assistantwire.CodeRoomLineSent:         {http.StatusConflict, "assistant-rooms.line_sent"},
	assistantwire.CodeRoomLineSecret:       {http.StatusConflict, "assistant-rooms.line_secret"},
	assistantwire.CodeRoomBusy:             {http.StatusTooManyRequests, "assistant-rooms.busy"},
	assistantwire.CodeRoomNames:            {http.StatusConflict, "assistant-rooms.names"},
	assistantwire.CodeRoomName:             {http.StatusBadRequest, "assistant-rooms.group_name"},
	assistantwire.CodeRoomPeople:           {http.StatusConflict, "assistant-rooms.group_people"},
}

// Register adds the rooms' routes to handle; owner guards those that only the owner's devices may call.
func (d *Domain) Register(handle func(string, http.HandlerFunc), owner func(http.HandlerFunc) http.HandlerFunc) {
	for _, r := range []struct {
		route string
		fn    http.HandlerFunc
	}{
		{assistantwire.RoomCreateRoute, d.createRoute},
		{assistantwire.RoomJoinRoute, d.joinRoute},
		{assistantwire.RoomAgreeRoute, d.agreeRoute},
		{assistantwire.RoomLeaveRoute, d.leaveRoute},
		{assistantwire.RoomLinesRoute, d.linesRoute},
		{assistantwire.RoomTasksRoute, d.tasksRoute},
		{assistantwire.RoomTaskRoute, d.taskRoute},
		{assistantwire.RoomSayRoute, d.sayRoute},
		{assistantwire.RoomReactionRoute, d.reactionRoute},
		{assistantwire.RoomUploadRoute, d.uploadRoute},
		{assistantwire.RoomAttachmentRoute, d.attachmentRoute},
		{assistantwire.RoomLineRoute, d.lineRoute},
		{assistantwire.RoomPatchRoute, d.patchRoute},
		{assistantwire.RoomPhotoRoute, d.photoRoute},
		{assistantwire.RoomGroupsRoute, d.groupRoute},
	} {
		handle(r.route, owner(r.fn))
	}
	handle(assistantwire.RoomSyncRoute, d.syncRoute) // the colleague's: its credential is checked there
}

// read decodes a bounded body; false: it has answered.
func (d *Domain) read(w http.ResponseWriter, r *http.Request, limit int64, into any) bool {
	return decoded(w, json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(into))
}

func decoded(w http.ResponseWriter, err error) bool {
	if err == nil {
		return true
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		apierr.WriteCode(w, http.StatusRequestEntityTooLarge, "payload_too_large", errors.New("request body is too large"))
		return false
	}
	apierr.Write(w, http.StatusBadRequest, fmt.Errorf("invalid JSON request body: %w", err))
	return false
}

// fail answers with err's code, in the request's language.
func (d *Domain) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, errFilesTooLarge) {
		apierr.WriteCode(w, http.StatusRequestEntityTooLarge, "payload_too_large", err)
		return
	}
	code := CodeOf(err)
	if f, ok := failures[code]; ok {
		body := apierr.CodeBody(w, f.status, code, i18n.Err(f.text))
		var failure *Failure
		if errors.As(err, &failure) && failure.Task != nil {
			body["task"] = failure.Task
		}
		apierr.WriteBody(w, f.status, body)
		return
	}
	if errors.Is(err, errBadRequest) || errors.Is(err, errText) {
		apierr.Write(w, http.StatusBadRequest, err)
		return
	}
	d.deps.Logf("rooms: %v", err)
	apierr.Write(w, http.StatusInternalServerError, i18n.Err("assistant-rooms.failed"))
}

// done answers a change with nothing to say, or with err.
func (d *Domain) done(w http.ResponseWriter, err error) {
	if err != nil {
		d.fail(w, err)
		return
	}
	apierr.WriteJSON(w, struct{}{})
}

func (d *Domain) createRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomCreate
	if !d.read(w, r, smallBody, &in) {
		return
	}
	code, err := d.invite(r, in)
	if err != nil {
		d.fail(w, err)
		return
	}
	lang := i18n.From(r.Context())
	if lang == "" {
		lang = i18n.FromRequest(r).Or(i18n.En)
	}
	apierr.WriteJSON(w, assistantwire.RoomInvitationText{
		Invitation: i18n.T(lang, "assistant-rooms.invitation", i18n.Args{"invitation": code}),
	})
}

// invite makes a room that waits for a colleague, and the invitation to it; the same request gets the same.
func (d *Domain) invite(r *http.Request, in assistantwire.RoomCreate) (string, error) {
	ctx := r.Context()
	if !validID(in.ID, roomPrefix) || !validCredential(in.Credential) {
		return "", badRequest(errors.New("an id of room_ and 24 hex digits and a credential"))
	}
	addresses, err := reachable(in.Addresses)
	if err != nil {
		return "", err
	}
	if !validPin(in.Pin) {
		return "", badRequest(errors.New("a pin is the SHA-256 of a key in base64url"))
	}
	st := d.store()
	if st == nil {
		return "", errNoStore
	}
	me, err := d.self(ctx)
	if err != nil {
		return "", err
	}
	profile, err := d.named(ctx)
	if err != nil {
		return "", err
	}
	room, found, err := st.Room(ctx, in.ID)
	if err != nil {
		return "", err
	}
	taken := Fail(assistantwire.CodeRoomTaken, errors.New("the id is taken"))
	if found {
		if room.Host != me || len(room.People) > 1 || room.Closed != nil {
			return "", taken
		}
	} else {
		created, err := st.Create(ctx, roomstore.Room{ID: in.ID, Host: me, Created: d.now(),
			People: []roomstore.Person{{Side: me, Profile: profileJSON(profile)}}})
		if err != nil || !created {
			return "", cmpErr(err, taken)
		}
		d.touched()
		d.poke()
	}
	return writeInvitation(assistantwire.RoomInvitation{V: assistantwire.RoomVersion, Addresses: addresses, Pin: in.Pin,
		Room: in.ID, Credential: in.Credential, Manager: d.deps.Manager}), nil
}

func (d *Domain) joinRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomInvitationText
	if !d.read(w, r, smallBody, &in) {
		return
	}
	id, err := d.join(r.Context(), in.Invitation)
	if err != nil {
		d.fail(w, err)
		return
	}
	apierr.WriteJSON(w, assistantwire.RoomJoined{ID: id})
}

func (d *Domain) agreeRoute(w http.ResponseWriter, r *http.Request) {
	d.done(w, d.agree(r.Context(), r.PathValue("id")))
}

func (d *Domain) leaveRoute(w http.ResponseWriter, r *http.Request) {
	d.done(w, d.leave(r.Context(), r.PathValue("id")))
}

func (d *Domain) linesRoute(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	out, err := d.lines(r.Context(), r.PathValue("id"), before, limit)
	if err != nil {
		d.fail(w, err)
		return
	}
	apierr.WriteJSON(w, out)
}

func taskCursor(r *http.Request, key string) (int64, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return 0, nil
	}
	seq, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seq < 0 {
		return 0, badRequest(errors.New("invalid task cursor"))
	}
	return seq, nil
}

func (d *Domain) tasksRoute(w http.ResponseWriter, r *http.Request) {
	before, err := taskCursor(r, "before")
	if err != nil {
		d.fail(w, err)
		return
	}
	asOf, err := taskCursor(r, "as_of_seq")
	if err != nil {
		d.fail(w, err)
		return
	}
	book, err := d.ownerTasks(r.Context(), r.PathValue("id"))
	if err != nil {
		d.fail(w, err)
		return
	}
	out, err := book.list(r.URL.Query().Get("filter"), before)
	if err != nil {
		d.fail(w, err)
		return
	}
	if asOf != 0 && out.AsOfSeq != asOf {
		d.fail(w, taskConflict(nil))
		return
	}
	apierr.WriteJSON(w, out)
}

func (d *Domain) taskRoute(w http.ResponseWriter, r *http.Request) {
	after, err := taskCursor(r, "after")
	if err != nil {
		d.fail(w, err)
		return
	}
	book, err := d.ownerTasks(r.Context(), r.PathValue("id"))
	if err != nil {
		d.fail(w, err)
		return
	}
	if l, ok := book.rejected[r.PathValue("task")]; ok {
		d.fail(w, failedCreate(l))
		return
	}
	out, err := book.detail(r.PathValue("task"), after)
	if err != nil {
		d.fail(w, err)
		return
	}
	apierr.WriteJSON(w, out)
}

func (d *Domain) sayRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomSay
	if !d.read(w, r, lineBody, &in) {
		return
	}
	d.postLine(w, r, in)
}

func (d *Domain) postLine(w http.ResponseWriter, r *http.Request, in assistantwire.RoomSay) {
	l, err := d.say(r.Context(), r.PathValue("id"), in)
	if err != nil {
		d.fail(w, err)
		return
	}
	apierr.WriteJSON(w, ownerView(l))
}

func (d *Domain) lineRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomLineDo
	if !d.read(w, r, smallBody, &in) {
		return
	}
	d.done(w, d.lineDo(r.Context(), r.PathValue("id"), r.PathValue("line"), in.Do))
}

func (d *Domain) patchRoute(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.RoomPatch
	if !d.read(w, r, smallBody, &in) {
		return
	}
	d.done(w, d.patch(r.Context(), r.PathValue("id"), in))
}

func (d *Domain) photoRoute(w http.ResponseWriter, r *http.Request) {
	data, ok, err := d.photo(r.Context(), r.PathValue("id"), r.PathValue("hash"))
	if err == nil && !ok {
		err = Fail(assistantwire.CodeRoomUnknown, errors.New("no such photo"))
	}
	if err != nil {
		d.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

// Only the encoded file data earns extra space. Charge unknown fields, file
// metadata and whitespace at their original wire size, even on a chunked request.
func readSync(w http.ResponseWriter, r *http.Request, in *assistantwire.RoomSync) error {
	raw, err := bus.ReadRelayed(w, r, assistantwire.RoomSyncBytes)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, in); err != nil {
		return err
	}
	size := len(raw)
	for _, frame := range in.Rooms {
		for _, line := range frame.Lines {
			for _, file := range line.Attachments {
				size -= base64.StdEncoding.EncodedLen(len(file.Data))
			}
		}
	}
	if size > assistantwire.RoomSyncBaseBytes {
		return &http.MaxBytesError{Limit: assistantwire.RoomSyncBaseBytes}
	}
	return nil
}

func (d *Domain) syncRoute(w http.ResponseWriter, r *http.Request) {
	room := r.PathValue("room_id")
	rooms, _ := extwire.A2APeers(r.Header.Values(assistantwire.ScopesHeader), extwire.ScopeA2ARoom)
	if !slices.Contains(rooms, room) {
		d.fail(w, Fail(assistantwire.CodeRoomKey, errors.New("not this room's credential")))
		return
	}
	var in assistantwire.RoomSync
	if !decoded(w, readSync(w, r, &in)) {
		return
	}
	out, err := d.Sync(r.Context(), room, in)
	switch {
	case r.Context().Err() != nil: // the caller left while the answer waited
	case err != nil:
		d.fail(w, err)
	default:
		apierr.WriteJSON(w, out)
	}
}
