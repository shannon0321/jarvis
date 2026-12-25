package agyhost

func execArgs(_ string, _ launchSpec, args []string) ([]string, error) { return args, nil }

func startArgs(dir, program string) []string { return []string{program, "node-agy-host", dir} }
