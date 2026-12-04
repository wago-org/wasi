package p3

import (
	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/commandconfig"
)

func terminalOptions(cfg Config) []component.Option {
	limit := cfg.Limits.MaxStreams
	if limit == 0 {
		limit = 256
	}
	return commandconfig.TerminalOptions(version, 0x030001, 0x030002, limit,
		commandconfig.Terminal(cfg.Stdin), commandconfig.Terminal(cfg.Stdout), commandconfig.Terminal(cfg.Stderr))
}
