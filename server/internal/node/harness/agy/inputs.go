package agy

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"time"
)

const inputPath = ".persona-inputs.json"

type clientInput struct {
	At time.Time `json:"at"`
	ID string    `json:"client_msg_id"`
}

func readClientInputs(brain *os.Root) (map[int]clientInput, error) {
	f, err := openRootFile(brain, inputPath)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[int]clientInput), nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var inputs map[int]clientInput
	err = json.NewDecoder(io.LimitReader(f, maxOverlayBytes)).Decode(&inputs)
	if inputs == nil && err == nil {
		inputs = make(map[int]clientInput)
	}
	return inputs, err
}

// RecordClientInput associates a native step with the id of the input
// observed by the controller. The native stamp distinguishes reused indices.
func (ref Ref) RecordClientInput(index int, at time.Time, id string) error {
	brain, err := ref.open()
	if err != nil {
		return err
	}
	defer brain.Close()
	inputs, err := readClientInputs(brain)
	if err != nil {
		return err
	}
	value := clientInput{At: at, ID: id}
	if inputs[index] == value {
		return nil
	}
	inputs[index] = value
	for key := range inputs {
		if key < index-4000 {
			delete(inputs, key)
		}
	}
	return writeMetadata(brain, inputPath, inputs)
}

func writeMetadata(brain *os.Root, path string, data any) error {
	label := make([]byte, 8)
	if _, err := rand.Read(label); err != nil {
		return err
	}
	tmp := path + "." + hex.EncodeToString(label)
	f, err := brain.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer brain.Remove(tmp)
	if err := errors.Join(json.NewEncoder(f).Encode(data), f.Close()); err != nil {
		return err
	}
	return brain.Rename(tmp, path)
}

func annotateInputs(steps []agyStep, inputs map[int]clientInput) []agyStep {
	if len(inputs) == 0 {
		return steps
	}
	out := append([]agyStep(nil), steps...)
	for i := range out {
		s := &out[i]
		if s.nativeClientID || s.ClientMsgID != "" || s.Type != "USER_INPUT" {
			continue
		}
		in, ok := inputs[s.seq-1]
		if ok && in.ID != "" && !in.At.IsZero() && in.At.Unix() == nativeTime(s.CreatedAt).Unix() {
			s.ClientMsgID = in.ID
			key := strconv.Itoa(s.seq) + "/" + in.ID
			s.record = mixHash(s.record, sha256.Sum256([]byte(key)))
		}
	}
	return out
}
