//go:build darwin && tinygo

// Package tinygodarwin supplements TinyGo's minimal macOS SDK with linker
// declarations for public socket and poll functions already provided by macOS.
package tinygodarwin

// #cgo LDFLAGS: -L. -lwago-wasi-sockets
import "C"

import _ "embed"

// Keep the linker declarations available in vendored Go modules.
//
//go:embed libwago-wasi-sockets.tbd
var sdkDeclarations string
