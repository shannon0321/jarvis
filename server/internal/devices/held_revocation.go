package devices

// heldCredentialRevoked records a signed-out device before reconciling its held messages.
func (d *Devices) heldCredentialRevoked(id string) {
	d.heldQueue().Revoke(id)
}
