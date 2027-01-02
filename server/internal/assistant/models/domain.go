package models

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Store interface {
	Setting(context.Context, string, any) (bool, error)
	PutSetting(context.Context, string, any) error
}

type Nodes interface {
	CheckLauncher(ctx context.Context, machine, launcher, model string) (proto.LauncherCheck, error)
}

type Changes interface {
	HealthChanged(context.Context, LauncherHealth)
}

type Dependencies struct {
	Metadata            ModelMetadata
	Quota               QuotaSource
	Publication         LauncherPublication
	Probe               ProbeSource
	ProbeTimeout        time.Duration
	CapabilitiesTimeout time.Duration
	Presets             PresetSource
	BuiltinPresets      string
	Store               func() Store
	Nodes               Nodes
	Changes             Changes
	Now                 func() time.Time
	Logf                func(string, ...any)
	HistoryTimeout      time.Duration
	StartTransportError func(error) bool
	MissingCode         func(string) string
}

type Domain struct {
	metadata            ModelMetadata
	quota               QuotaSource
	publication         LauncherPublication
	probe               ProbeSource
	probeTimeout        time.Duration
	modelProbe          time.Duration // a launchers test's bound on each model (ModelProbeTimeout)
	capabilitiesTimeout time.Duration
	quotas              quotaCache
	presets             PresetSource
	builtinPresets      func() []builtinPreset
	store               func() Store
	nodes               Nodes
	changes             Changes
	now                 func() time.Time
	logf                func(string, ...any)
	historyTimeout      time.Duration
	startTransportError func(error) bool
	missingCode         func(string) string
	health              healthBook
}

func New(deps Dependencies) *Domain {
	return &Domain{
		metadata: deps.Metadata, quota: deps.Quota, presets: deps.Presets, publication: deps.Publication,
		probe: deps.Probe, probeTimeout: deps.ProbeTimeout, capabilitiesTimeout: deps.CapabilitiesTimeout, builtinPresets: sync.OnceValue(func() []builtinPreset { return readPresets(deps.BuiltinPresets) }),
		store: deps.Store, nodes: deps.Nodes, changes: deps.Changes, now: deps.Now, logf: deps.Logf,
		historyTimeout: deps.HistoryTimeout, startTransportError: deps.StartTransportError, missingCode: deps.MissingCode,
	}
}

// Now returns the current UTC time from the domain clock (falling back to time.Now if unset).
func (d *Domain) Now() time.Time {
	if d != nil && d.now != nil {
		return d.now().UTC()
	}
	return time.Now().UTC()
}
