package assistantwire

// The pair's photos and colour and the person's name and team (assistant/owner): GET /api/v1/assistant says them as owner, OwnerRoute
// changes them and OwnerEvent tells the apps.

// OwnerRoute takes an OwnerPut and answers the Owner; full devices only.
const OwnerRoute = "PUT /api/v1/assistant/owner"

func init() { Routes = append(Routes, OwnerRoute) }

// OwnerEvent is the apps' message of a change: {type, owner}, the whole Owner.
const OwnerEvent = "assistant_owner"

// CodeBadPhoto refuses a photo that is not a square JPEG of 64 to 512 px in at most 32 KB, as a data URL, and
// CodeBadTeam a team of more than 40 characters or with a control or text-direction character. A refused name has
// identity.CodeReservedName or identity.CodeBadName.
const (
	CodeBadPhoto = "bad_photo"
	CodeBadTeam  = "bad_team"
)

// Owner is the person the assistant serves.
type Owner struct {
	// Name is the one in effect: saved in the app, else manager.json's assistant.owner, else "".
	Name string `json:"name"`
	// Team is where the person works, "Billing" for one, "" when they said none. It is always sent, so that a page can tell
	// a manager that keeps one from one of before, which sends none.
	Team string `json:"team"`
	// Photo is a JPEG data URL, left out when there is none.
	Photo string `json:"photo,omitempty"`
	// AssistantPhoto is the assistant's JPEG data URL. An empty string selects the chosen look.
	// Its presence tells the app this manager supports assistant photos.
	AssistantPhoto string `json:"assistant_photo"`
	// Hue is the colour the person and their assistant share: red, orange, amber, green, teal, blue, purple or pink.
	Hue string `json:"hue"`
	// Chosen: a name was saved in the app.
	Chosen bool `json:"chosen"`
}

// OwnerPut is OwnerRoute's body. A field left out stays as it is; an empty string clears either photo or the team.
type OwnerPut struct {
	Name           *string `json:"name,omitempty"`
	Team           *string `json:"team,omitempty"`
	Photo          *string `json:"photo,omitempty"`
	AssistantPhoto *string `json:"assistant_photo,omitempty"`
}
