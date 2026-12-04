package commandconfig

import (
	"context"
	"fmt"
	"os"
	"sync"

	component "github.com/wago-org/component-model"
)

// Terminal reports whether the supplied raw Go stream is a terminal.
func Terminal(stream any) bool {
	if writer, ok := stream.(*serialOutput); ok {
		stream = writer.Writer
	}
	file, ok := stream.(*os.File)
	return ok && file != nil && isTerminal(file)
}

type terminalHandles struct {
	resources *component.HandleTable
	mu        sync.Mutex
	count     uint32
	limit     uint32
}

func (h *terminalHandles) open(tag, rep uint32) (uint32, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count >= h.limit {
		return 0, fmt.Errorf("wasi: terminal handle capacity exceeded")
	}
	handle, err := h.resources.TryNewOwn(tag, rep)
	if err != nil {
		return 0, err
	}
	h.count++
	return handle, nil
}

func (h *terminalHandles) drop(context.Context, uint32) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count != 0 {
		h.count--
	}
	return nil
}

// TerminalOptions registers the stable CLI discovery functions for one preview.
// These resources carry terminal identity and expose no methods.
func TerminalOptions(version string, inputTag, outputTag, limit uint32, stdin, stdout, stderr bool) []component.Option {
	handles := &terminalHandles{limit: limit}
	t := component.NewTypeTable()
	into := t.Option(t.Own(inputTag))
	out := t.Option(t.Own(outputTag))
	options := []component.Option{
		component.WithResourceTag("wasi:cli/terminal-input"+version, "terminal-input", inputTag),
		component.WithResourceTag("wasi:cli/terminal-output"+version, "terminal-output", outputTag),
		component.WithResourcesHook(func(table *component.HandleTable) { handles.resources = table }),
		component.WithHostResourceDtor(inputTag, handles.drop),
		component.WithHostResourceDtor(outputTag, handles.drop),
	}
	for _, stream := range []struct {
		name, resource string
		present        bool
		tag, rep       uint32
		typ            component.TypeRef
	}{
		{"stdin", "terminal-input", stdin, inputTag, 1, into},
		{"stdout", "terminal-output", stdout, outputTag, 2, out},
		{"stderr", "terminal-output", stderr, outputTag, 3, out},
	} {
		iface := "wasi:cli/terminal-" + stream.name + version
		get := func(context.Context, []component.Value) ([]component.Value, error) {
			if !stream.present {
				return []component.Value{nil}, nil
			}
			handle, err := handles.open(stream.tag, stream.rep)
			if err != nil {
				return nil, err
			}
			return []component.Value{handle}, nil
		}
		options = append(options, component.WithResourceTag(iface, stream.resource, stream.tag),
			component.WithImportCustom(iface, "get-terminal-"+stream.name, get, t.Func(nil, stream.typ), t.Resolver()))
	}
	return options
}
