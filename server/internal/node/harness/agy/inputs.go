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

// ClientInput ties the delivery and its admission into a running prompt to the exported input.
type ClientInput struct {
	Steer bool      `json:"steer,omitempty"`
	At    time.Time `json:"at"`
	ID    string    `json:"client_msg_id"`
}

func readClientInputs(brain *os.Root) (map[int]ClientInput, error) {
	f, err := openRootFile(brain, inputPath)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[int]ClientInput), nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var inputs map[int]ClientInput
	err = json.NewDecoder(io.LimitReader(f, maxOverlayBytes)).Decode(&inputs)
	if inputs == nil && err == nil {
		inputs = make(map[int]ClientInput)
	}
	return inputs, err
}

// RecordClientInput associates a native step with the input and delivery mode
// observed by the controller. The native stamp distinguishes reused indices.
func (ref Ref) RecordClientInput(index int, value ClientInput) error {
	brain, err := ref.open()
	if err != nil {
		return err
	}
	defer brain.Close()
	inputs, err := readClientInputs(brain)
	if err != nil {
		return err
	}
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

func annotateInputs(steps []agyStep, inputs map[int]ClientInput) []agyStep {
	if len(inputs) == 0 {
		return steps
	}
	out := append([]agyStep(nil), steps...)
	for i := range out {
		s := &out[i]
		if StepType(s.Type) != "USER_INPUT" {
			continue
		}
		in, ok := inputs[s.seq-1]
		if !ok || in.At.IsZero() || in.At.Unix() != nativeTime(s.CreatedAt).Unix() {
			continue
		}
		if s.nativeClientID && (!in.Steer || s.ClientMsgID != in.ID) {
			continue
		}
		s.ClientMsgID, s.steer = in.ID, in.Steer
		key := strconv.Itoa(s.seq) + "/" + strconv.FormatBool(in.Steer) + "/" + in.ID
		s.record = mixHash(s.record, sha256.Sum256([]byte(key)))
	}
	return out
}
