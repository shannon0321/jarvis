package prompts

// DeliveryUpdate is a change of a pull or merge request an accepted to-do delivered (assistant/artifactwatch), as its
// supervision entry tells the conversation that dispatched the to-do. State is open, merged or closed; Review, Checks
// and Head are the probe program's words.
type DeliveryUpdate struct {
	URL, State, Review, Checks, Head string
}

// RenderDeliveryUpdate renders assistant/delivery_update.
func RenderDeliveryUpdate(d DeliveryUpdate) string { return render("assistant/delivery_update", d) }
