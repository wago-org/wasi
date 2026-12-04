package p3

import (
	"context"
	"errors"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	wagoplugin "github.com/wago-org/wago/plugin"
	"github.com/wago-org/wago/plugin/command"
	"github.com/wago-org/wasi/internal/commandconfig"
	"github.com/wago-org/wasi/p2"
)

// ID is the canonical Preview 3 provider ID.
const ID = "github.com/wago-org/wasi/p3"

// Service executes a Preview 3 command using the provider's reviewed config.
type Service interface {
	Run(context.Context, []byte) error
}

var Contract = wagoplugin.NewContract[Service](ID+"/command", 1)

// Definition returns the Preview 3 provider's metadata.
func Definition() wago.PluginDefinition {
	def := p2.Definition()
	def.ID = ID
	def.Name = "WASI Preview 3"
	def.Description = "Experimental WASI 0.3 commands with native async streams and clocks."
	def.Authorities[0].Reason = "expose this runtime's immutable argv through WASI 0.3"
	def.Provides = []wago.ContractSpec{Contract.Spec(), command.Contract.Spec()}
	return def
}

// Provider returns the side-effect-free Preview 3 catalog entry.
func Provider() wago.PluginProvider {
	return wago.PluginProvider{
		Definition:     Definition(),
		New:            func() wago.Plugin { return new(providerPlugin) },
		ValidateConfig: p2.Provider().ValidateConfig,
	}
}

type providerPlugin struct {
	components *wagoplugin.Ref[component.Service]
	arguments  *wago.GuestArgumentsAccess
	cfg        Config
}

func (p *providerPlugin) Register(reg *wago.Registrar) error {
	var raw commandconfig.Config[Preopen, Limits]
	if err := reg.Config(&raw); err != nil {
		return err
	}
	var err error
	p.components, err = wagoplugin.Require(reg, component.Contract)
	if err != nil {
		return err
	}
	p.arguments, err = reg.GuestArguments()
	if err != nil {
		return err
	}
	p.cfg.Stdin, p.cfg.Stdout, p.cfg.Stderr = raw.IO()
	if raw.Env != nil {
		p.cfg.Env = append([]string(nil), (*raw.Env)...)
	}
	if raw.Mounts != nil {
		p.cfg.Mounts = append([]Preopen(nil), (*raw.Mounts)...)
	}
	if raw.Limits != nil {
		p.cfg.Limits = *raw.Limits
	}
	if err := wagoplugin.Provide(reg, Contract, Service(p)); err != nil {
		return err
	}
	return wagoplugin.Provide(reg, command.Contract, command.Runner(p))
}

func (p *providerPlugin) Run(ctx context.Context, wasm []byte) error {
	args, err := p.arguments.Args()
	if err != nil {
		return err
	}
	cfg := p.cfg
	cfg.Args = args
	return p.components.With(func(components component.Service) error {
		return Run(ctx, components, wasm, cfg)
	})
}

func (*providerPlugin) Matches(wasm []byte) (bool, error) {
	name, err := runExport(wasm)
	return name != "", err
}

func (p *providerPlugin) RunCommand(ctx context.Context, wasm []byte) (uint32, error) {
	err := p.Run(ctx, wasm)
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code, nil
	}
	return 0, err
}

// CommandPriority lets the CLI prefer Preview 3 when a component exports both run interfaces.
func (*providerPlugin) CommandPriority() int { return 3 }
