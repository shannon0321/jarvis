package conversationlog

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type counts [3]*int64

func counters(u proto.TokenUsage) counts {
	fields := u.ReportedFields
	var c counts
	if (fields == nil || fields.Input) && u.Input >= 0 && u.CacheWrite >= 0 {
		c[0] = proto.Int64(u.Input + u.CacheWrite)
	}
	if (fields == nil || fields.Cached) && u.CacheRead >= 0 {
		c[1] = proto.Int64(u.CacheRead)
	}
	if (fields == nil || fields.Output) && u.Output >= 0 {
		c[2] = proto.Int64(u.Output)
	}
	return c
}

func countTokens(telemetry *proto.TurnTelemetry, usage []proto.TokenUsage) {
	type reportKey struct {
		id, model string
		fast      bool
	}
	reports := make(map[reportKey]counts)
	var total [3]int64
	var reported [3]int
	var requests int
	add := func(c counts) {
		requests++
		for index, value := range c {
			if value != nil {
				total[index] += *value
				reported[index]++
			}
		}
	}
	for _, u := range usage {
		if strings.HasPrefix(u.ID, "agent:") {
			continue // child execution has its own turn(s)
		}
		reading := counters(u)
		if u.ID == "" {
			add(reading)
			continue
		}
		key := reportKey{u.ID, u.Model, u.Fast}
		prior := reports[key]
		for index, value := range reading {
			if value != nil && (prior[index] == nil || *prior[index] < *value) {
				prior[index] = value
			}
		}
		reports[key] = prior
	}
	for _, report := range reports {
		add(report)
	}
	if requests == 0 {
		return
	}
	fields := [3]**int64{&telemetry.InputTokens, &telemetry.CachedTokens, &telemetry.OutputTokens}
	known := 0
	for index, target := range fields {
		if reported[index] == requests {
			*target = proto.Int64(total[index])
			known++
		}
	}
	switch known {
	case 3:
		telemetry.TokenUsage = "reported"
	case 1, 2:
		telemetry.TokenUsage = "partial"
	}
}
