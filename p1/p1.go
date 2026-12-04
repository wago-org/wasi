// Package p1 provides WASI Preview 1 for Wago under the standard
// wasi_snapshot_preview1 Wasm import module.
package p1

import (
	wago "github.com/wago-org/wago"
	"github.com/wago-org/wasi/internal/core"
)

const (
	ID     = "github.com/wago-org/wasi/p1"
	Module = "wasi_snapshot_preview1"

	CapFDRead          = core.CapFDRead
	CapFDWrite         = core.CapFDWrite
	CapFDManage        = core.CapFDManage
	CapPathRead        = core.CapPathRead
	CapPathOpen        = core.CapPathOpen
	CapPathWrite       = core.CapPathWrite
	CapArgumentsRead   = core.CapArgumentsRead
	CapEnvironmentRead = core.CapEnvironmentRead
	CapClockRead       = core.CapClockRead
	CapRandomRead      = core.CapRandomRead
	CapProcessExit     = core.CapProcessExit
	CapPoll            = core.CapPoll
	CapSchedulerYield  = core.CapSchedulerYield
	CapSocket          = core.CapSocket
	CapUnsupported     = core.CapUnsupported
)

type Config = core.Config
type Preopen = core.Preopen
type ClockSource = core.ClockSource
type SocketOpener = core.SocketOpener
type SocketHandleOpener = core.SocketHandleOpener

func Definition() wago.PluginDefinition {
	return core.Definition(
		ID,
		"WASI Preview 1",
		"Preview 1 for core WebAssembly modules.",
		wago.Experimental,
		Module,
	)
}

func Provider() wago.PluginProvider { return core.Provider(Definition(), Module) }

func Imports(cfg Config) *wago.Imports { return core.Imports(Module, cfg) }

// NewImports establishes the configured preopens for one instance and
// returns a cleanup function. Call cleanup when the instance closes.
func NewImports(cfg Config) (*wago.Imports, func(), error) {
	return core.NewImports(Module, cfg)
}
