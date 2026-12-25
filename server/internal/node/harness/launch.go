package harness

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
