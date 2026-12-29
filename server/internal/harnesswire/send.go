package harnesswire

import "encoding/json"

// SendReceipt contains only what a successful runtime send reported. Native
// acceptance and queuing do not establish application in the transcript.
type SendReceipt struct {
	Accepted, Queued, Sent bool
}

func ReadSendReceipt(raw json.RawMessage) SendReceipt {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return SendReceipt{}
	}
	var delivered string
	_ = json.Unmarshal(fields["delivered"], &delivered)
	return SendReceipt{
		Accepted: string(fields["accepted"]) == "true",
		Queued:   string(fields["queued"]) == "true",
		Sent:     delivered == "sent",
	}
}
