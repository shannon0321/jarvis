package hub

// resumeWrites wakes Web Push persistence after a snapshot pause ends (quiesce.go).
func (p *Pusher) resumeWrites() {
	if p == nil {
		return
	}
	p.web.resumeWrites()
}
