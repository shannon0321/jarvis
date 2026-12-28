package harness

import "time"

// SessionOpenTimeout is the native session handshake budget. The host must
// allow the driver time to report its result after that budget is spent.
const SessionOpenTimeout = 2 * time.Minute

// PositionalCommand is a launcher's command line with the session to resume and the first message as its arguments.
func PositionalCommand(launcher, resume, prompt string, quote, argument func(string) string) string {
	if resume != "" {
		launcher += " resume " + quote(resume)
	}
	if prompt != "" {
		launcher += " " + quote(argument(prompt))
	}
	return launcher
}
