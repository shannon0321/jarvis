package approval

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func ValidDecision(ctx context.Context, ix proto.Interaction, r proto.Resolution, now time.Time) bool {
	d := assistantwire.DecisionOf(ctx)
	return devicewire.IsOwnerAnswer(ctx) && d.DeviceID != "" && d.InteractionID == ix.ID && d.Issuer != "" && d.ManagerID != "" &&
		ix.AcceptsConnectionDecision(r) && ix.Connection.Issuer == d.Issuer && ix.Connection.Manager == d.ManagerID && now.Before(ix.ExpiresAt)
}

const redactedValue = "<redacted>"

var secretWord = lazyre.New(`(?i)pass|secret|token|credential|api[_-]?key|private|otp|pin\b`)

// SecretName is whether a card's field or property of this name holds a credential, whatever the card says about it: a
// history that hides one field too many loses nothing a person needs.
func SecretName(name string) bool { return proto.SecretKey(name) || secretWord.MatchString(name) }

// Redacted is the resolution as the history keeps it: secret fields say they were filled in, not what with. A secret
// card's typed text is masked here too; a terminal's other text reaches the channels as typed and only the history masks
// it (resolveRemembered's kept).
func Redacted(ix proto.Interaction, r proto.Resolution) proto.Resolution {
	if ix.Secret && r.Text != "" {
		r.Text = redactedValue
	}
	if len(r.Values) > 0 {
		secret := map[string]bool{}
		for _, f := range ix.Fields {
			secret[f.Key] = f.Secret
		}
		vals := make(map[string]string, len(r.Values))
		for k, v := range r.Values {
			if secret[k] || SecretName(k) {
				v = redactedValue
			}
			vals[k] = v
		}
		r.Values = vals
	}
	if len(r.Content) > 0 {
		var schema struct {
			Properties map[string]struct {
				Format    string `json:"format"`
				WriteOnly bool   `json:"writeOnly"`
			} `json:"properties"`
		}
		if ix.Elicitation != nil {
			_ = json.Unmarshal(ix.Elicitation.RequestedSchema, &schema)
		}
		content := make(map[string]any, len(r.Content))
		for k, v := range r.Content {
			p := schema.Properties[k]
			if p.Format == "password" || p.WriteOnly || SecretName(k) {
				v = redactedValue
			}
			content[k] = v
		}
		r.Content = content
	}
	return r
}

// DeclaredValues are the values of the fields ix declares; any other key is dropped as the answer comes in: nothing
// reads one, and the history and everyone told of the answer would get it as typed.
func DeclaredValues(ix proto.Interaction, values map[string]string) map[string]string {
	if len(values) == 0 {
		return values
	}
	var out map[string]string
	for _, f := range ix.Fields {
		if v, ok := values[f.Key]; ok {
			if out == nil {
				out = map[string]string{}
			}
			out[f.Key] = v
		}
	}
	return out
}

// HasSecretField: ix asks for something the history redacts (a password).
func HasSecretField(ix proto.Interaction) bool {
	for _, f := range ix.Fields {
		if f.Secret {
			return true
		}
	}
	return false
}
