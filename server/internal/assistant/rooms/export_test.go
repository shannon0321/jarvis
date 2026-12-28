package rooms

// Looked is how many lines of room are noted as looked at.
func (d *Domain) Looked(room string) (n int) {
	d.with(room, func(l *live) { n = len(l.looked) })
	return n
}
