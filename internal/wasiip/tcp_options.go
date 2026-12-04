package wasiip

import (
	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
)

type TCPOptionSpec struct {
	Name, TypeName string
	ID             socketnet.TCPOption
}

var TCPOptions = []TCPOptionSpec{
	{"keep-alive-enabled", "bool", socketnet.KeepAlive},
	{"keep-alive-idle-time", "u64", socketnet.KeepAliveIdle},
	{"keep-alive-interval", "u64", socketnet.KeepAliveInterval},
	{"keep-alive-count", "u32", socketnet.KeepAliveCount},
	{"hop-limit", "u8", socketnet.HopLimit},
	{"receive-buffer-size", "u64", socketnet.ReceiveBuffer},
	{"send-buffer-size", "u64", socketnet.SendBuffer},
}

func (o TCPOptionSpec) Value(raw uint64) component.Value {
	switch o.TypeName {
	case "bool":
		return raw != 0
	case "u8", "u32":
		return uint32(raw)
	default:
		return raw
	}
}

func TCPOptionValue(value component.Value) uint64 {
	switch value := value.(type) {
	case bool:
		if value {
			return 1
		}
	case uint32:
		return uint64(value)
	case uint64:
		return value
	}
	return 0
}
