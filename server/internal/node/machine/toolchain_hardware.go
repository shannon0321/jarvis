package machine

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var toolchainPctRe = lazyre.New(`(\d{1,3})%`)

func probeToolchainHardware(
	ctx context.Context,
	deps toolchainDeps,
	probeEnv []string,
	searchDirs []string,
) *proto.ToolchainHardware {
	hw := &proto.ToolchainHardware{}

	// 1. NVIDIA GPU via nvidia-smi (if present on PATH or standard locations).
	if smi := deps.lookPathIn("nvidia-smi", searchDirs); smi != "" {
		cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
		out, err := deps.run(cctx, probeEnv, smi, "--query-gpu=name,memory.total,driver_version", "--format=csv,noheader,nounits")
		cancel()
		if err == nil {
			hw.GPUs = append(hw.GPUs, parseNvidiaSMI(string(out))...)
		}
	}

	// 2. macOS Apple Silicon / chip info.
	if deps.goos == "darwin" {
		cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
		out, err := deps.run(cctx, probeEnv, "sysctl", "-n", "machdep.cpu.brand_string")
		cancel()
		if err == nil {
			chip := strings.TrimSpace(string(out))
			if chip != "" {
				hw.Chip = redactToolchainText(chip)
				if strings.HasPrefix(chip, "Apple ") && len(hw.GPUs) == 0 {
					hw.GPUs = append(hw.GPUs, proto.ToolchainGPU{
						Name:    chip + " GPU",
						Vendor:  "apple",
						Unified: true,
					})
				}
			}
		}
	}

	// 3. Optional laptop power / battery / sleep state.
	hw.Power = probeToolchainPower(ctx, deps, probeEnv)

	if hw.Chip == "" && len(hw.GPUs) == 0 && hw.Power == nil {
		return nil
	}
	return hw
}

func parseNvidiaSMI(out string) []proto.ToolchainGPU {
	var gpus []proto.ToolchainGPU
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 1 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if name == "" {
			continue
		}
		gpu := proto.ToolchainGPU{
			Name:   redactToolchainText(name),
			Vendor: "nvidia",
		}
		if len(parts) >= 2 {
			vramStr := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(parts[1]), "MiB"))
			if v, err := strconv.ParseInt(vramStr, 10, 64); err == nil && v > 0 {
				gpu.VRAMMB = v
			}
		}
		if len(parts) >= 3 {
			drv := strings.TrimSpace(parts[2])
			if drv != "" && !strings.EqualFold(drv, "[N/A]") {
				gpu.Driver = redactToolchainText(drv)
			}
		}
		gpus = append(gpus, gpu)
	}
	return gpus
}

func probeToolchainPower(ctx context.Context, deps toolchainDeps, probeEnv []string) *proto.ToolchainPower {
	switch deps.goos {
	case "linux":
		return probeLinuxPower(deps)
	case "darwin":
		return probeDarwinPower(ctx, deps, probeEnv)
	default:
		return nil
	}
}

func probeLinuxPower(deps toolchainDeps) *proto.ToolchainPower {
	const base = "/sys/class/power_supply"
	entries, err := deps.readDir(base)
	if err != nil {
		return nil
	}
	var (
		hasBattery bool
		pct        *int
		charging   *bool
		acOnline   *bool
	)
	for _, e := range entries {
		name := e.Name()
		dir := filepath.Join(base, name)
		typBytes, _ := deps.readFile(filepath.Join(dir, "type"))
		typ := strings.TrimSpace(string(typBytes))
		if typ == "Battery" || strings.HasPrefix(name, "BAT") {
			capBytes, capErr := deps.readFile(filepath.Join(dir, "capacity"))
			if capErr == nil {
				if v, convErr := strconv.Atoi(strings.TrimSpace(string(capBytes))); convErr == nil && v >= 0 && v <= 100 {
					hasBattery = true
					val := v
					pct = &val
				}
			}
			stBytes, stErr := deps.readFile(filepath.Join(dir, "status"))
			if stErr == nil {
				hasBattery = true
				st := strings.TrimSpace(string(stBytes))
				c := strings.EqualFold(st, "Charging") || strings.EqualFold(st, "Full")
				charging = &c
			}
		} else if typ == "Mains" || strings.HasPrefix(name, "AC") || strings.HasPrefix(name, "ADP") {
			if onlineBytes, oErr := deps.readFile(filepath.Join(dir, "online")); oErr == nil {
				on := strings.TrimSpace(string(onlineBytes)) == "1"
				acOnline = &on
			}
		}
	}
	if !hasBattery {
		return nil
	}
	source := "unknown"
	if acOnline != nil {
		if *acOnline {
			source = "ac"
		} else {
			source = "battery"
		}
	} else if charging != nil && *charging {
		source = "ac"
	} else {
		source = "battery"
	}

	sleepState := ""
	if memSleep, err := deps.readFile("/sys/power/mem_sleep"); err == nil {
		for _, tok := range strings.Fields(string(memSleep)) {
			if strings.HasPrefix(tok, "[") && strings.HasSuffix(tok, "]") {
				sleepState = strings.Trim(tok, "[]")
				break
			}
		}
	}

	return &proto.ToolchainPower{
		HasBattery:     true,
		BatteryPercent: pct,
		Charging:       charging,
		Source:         source,
		SleepState:     sleepState,
	}
}

func probeDarwinPower(ctx context.Context, deps toolchainDeps, probeEnv []string) *proto.ToolchainPower {
	cctx, cancel := context.WithTimeout(ctx, toolchainCmdTimeout)
	out, err := deps.run(cctx, probeEnv, "pmset", "-g", "batt")
	cancel()
	if err != nil {
		return nil
	}
	text := string(out)
	if !strings.Contains(text, "InternalBattery") {
		return nil
	}
	p := &proto.ToolchainPower{
		HasBattery: true,
		Source:     "unknown",
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "'ac power'") {
		p.Source = "ac"
	} else if strings.Contains(lower, "'battery power'") {
		p.Source = "battery"
	}
	if m := toolchainPctRe.FindStringSubmatch(text); len(m) > 1 {
		if v, convErr := strconv.Atoi(m[1]); convErr == nil && v >= 0 && v <= 100 {
			p.BatteryPercent = &v
		}
	}
	if strings.Contains(lower, "discharging") {
		c := false
		p.Charging = &c
	} else if strings.Contains(lower, "charging;") || strings.Contains(lower, "charged;") || strings.Contains(lower, "finishing charge") {
		c := true
		p.Charging = &c
	}

	// Best-effort sleep assertion check.
	actx, acancel := context.WithTimeout(ctx, toolchainCmdTimeout)
	aout, aerr := deps.run(actx, probeEnv, "pmset", "-g", "assertions")
	acancel()
	if aerr == nil {
		atext := string(aout)
		if strings.Contains(atext, "PreventUserIdleSystemSleep 1") || strings.Contains(atext, "PreventSystemSleep         1") {
			p.SleepState = "prevent_sleep"
		} else {
			p.SleepState = "normal"
		}
	}
	return p
}
