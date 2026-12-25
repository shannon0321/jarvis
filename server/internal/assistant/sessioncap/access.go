package sessioncap

import "encoding/json"

// ToolAccess is the policy and extension scope of a model's tool session.
type ToolAccess struct {
	Policy
	Assistant     bool
	ExtensionTags []string
}

func LoadToolAccess(home string, ref Session, role Role, allowed []string, assistant, work bool, contributions func() []json.RawMessage) (ToolAccess, error) {
	policy := Builtin(role, allowed)
	if ref.ID != "" && role != "" {
		var profiles []json.RawMessage
		if contributions != nil {
			profiles = contributions()
		}
		var err error
		policy, err = Load(home, ref, policy, profiles)
		if err != nil {
			return ToolAccess{}, err
		}
	}
	access := ToolAccess{Policy: policy, Assistant: assistant && !work && (role == Assistant || role == Main || role == Guest)}
	if !work && role != "" && role != Supervisor {
		access.ExtensionTags = []string{"extension:shared"}
		if access.Assistant {
			access.ExtensionTags = append(access.ExtensionTags, "extension:assistant")
		}
		if role == Guest {
			access.ExtensionTags = append(access.ExtensionTags, "extension:guest")
		}
	}
	return access, nil
}
