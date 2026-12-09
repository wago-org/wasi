package wasihttp

import (
	"context"
	"errors"
	"math"
	"sync"

	component "github.com/wago-org/component-model"
)

var errResources = errors.New("wasi http: resource limit reached")

// Resources tracks host representations for one component instance.
type Resources[T any] struct {
	Tag   uint32
	Limit uint32
	Close func(T) error

	mu      sync.Mutex
	values  map[uint32]T
	next    uint32
	handles *component.HandleTable
}

func (r *Resources[T]) Options(iface, name string) []component.Option {
	return []component.Option{
		component.WithResourceTag(iface, name, r.Tag),
		component.WithResourcesHook(func(handles *component.HandleTable) { r.handles = handles }),
		component.WithHostResourceDtor(r.Tag, func(_ context.Context, rep uint32) error {
			value := r.Take(rep)
			if r.Close != nil {
				return r.Close(value)
			}
			return nil
		}),
	}
}

func (r *Resources[T]) AddRep(value T) (uint32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.next == math.MaxUint32 || uint64(len(r.values)) >= uint64(r.Limit) {
		return 0, errResources
	}
	if r.values == nil {
		r.values = make(map[uint32]T)
	}
	r.next++
	r.values[r.next] = value
	return r.next, nil
}

func (r *Resources[T]) Add(value T) ([]component.Value, error) {
	rep, err := r.AddRep(value)
	if err != nil {
		return nil, err
	}
	return []component.Value{rep}, nil
}

// AddOwned registers a value and returns its component handle. On error the
// caller still owns the value and is responsible for closing it.
func (r *Resources[T]) AddOwned(value T) (uint32, error) {
	rep, err := r.AddRep(value)
	if err != nil {
		return 0, err
	}
	handle, err := r.handles.TryNewOwn(r.Tag, rep)
	if err != nil {
		r.mu.Lock()
		delete(r.values, rep)
		r.mu.Unlock()
		return 0, err
	}
	return handle, nil
}

// CloseOwned releases a handle that the host could not hand to the guest.
func (r *Resources[T]) CloseOwned(handle uint32) error {
	rep, err := r.handles.TakeOwn(r.Tag, handle)
	if err != nil {
		return err
	}
	value := r.Take(rep)
	if r.Close != nil {
		return r.Close(value)
	}
	return nil
}

func (r *Resources[T]) Get(value component.Value) T {
	rep, ok := value.(uint32)
	if !ok {
		var zero T
		return zero
	}
	r.mu.Lock()
	v := r.values[rep]
	r.mu.Unlock()
	return v
}

func (r *Resources[T]) Take(rep uint32) T {
	r.mu.Lock()
	value := r.values[rep]
	delete(r.values, rep)
	r.mu.Unlock()
	return value
}

func OK(value component.Value) []component.Value {
	return []component.Value{component.ResultValue{Payload: value}}
}

func Failure(code uint32) []component.Value {
	return []component.Value{component.ResultValue{IsErr: true, Payload: component.VariantValue{Disc: code}}}
}

func Bind(t *component.TypeTable, iface, name string, params []component.TypeRef, result component.TypeRef, fn component.HostFunc) component.Option {
	return component.WithImportCustom(iface, name, fn, t.Func(params, result), t.Resolver())
}

func FieldsOptions(iface string, fields *Resources[*Fields], preview3 bool) []component.Option {
	t := component.NewTypeTable()
	str, boolean := component.Prim("string"), component.Prim("bool")
	value := t.List(component.Prim("u8"))
	values := t.List(value)
	entries := t.List(t.Tuple(str, value))
	own, borrow := t.Own(fields.Tag), t.Borrow(fields.Tag)
	cases := []component.VariantCaseSpec{{Name: "invalid-syntax"}, {Name: "forbidden"}, {Name: "immutable"}}
	copyAll := "entries"
	if preview3 {
		cases = append(cases, component.VariantCaseSpec{Name: "size-exceeded"}, component.VariantCaseSpec{Name: "other", Type: t.Option(str)})
		copyAll = "copy-all"
	}
	code := t.Variant(cases...)
	status := t.Result(component.TypeRef{}, code)
	bind := func(name string, params []component.TypeRef, result component.TypeRef, fn component.HostFunc) component.Option {
		return Bind(t, iface, name, params, result, fn)
	}
	fieldError := func(code FieldError) []component.Value {
		if code == SizeExceeded && !preview3 {
			code = Forbidden
		}
		return Failure(uint32(code))
	}
	asValues := func(values []string) []component.Value {
		out := make([]component.Value, len(values))
		for i, value := range values {
			out[i] = []byte(value)
		}
		return out
	}
	update := func(action string) component.HostFunc {
		return func(_ context.Context, args []component.Value) ([]component.Value, error) {
			f, name := fields.Get(args[0]), args[1].(string)
			var values []string
			var old []string
			switch action {
			case "set":
				for _, value := range args[2].([]component.Value) {
					values = append(values, fieldText(value))
				}
			case "append":
				values = []string{fieldText(args[2])}
			case "get-and-delete":
				old = f.Get(name)
			}
			if code, ok := f.Change(name, values, action != "append"); !ok {
				return fieldError(code), nil
			}
			if action == "get-and-delete" {
				return OK(asValues(old)), nil
			}
			return OK(nil), nil
		}
	}
	opts := append(fields.Options(iface, "fields"),
		bind("[constructor]fields", nil, own, func(context.Context, []component.Value) ([]component.Value, error) {
			return fields.Add(&Fields{})
		}),
		bind("[static]fields.from-list", []component.TypeRef{entries}, t.Result(own, code), func(_ context.Context, args []component.Value) ([]component.Value, error) {
			f := &Fields{}
			for _, value := range args[0].([]component.Value) {
				entry := value.([]component.Value)
				if failure, ok := f.Change(entry[0].(string), []string{fieldText(entry[1])}, false); !ok {
					return fieldError(failure), nil
				}
			}
			handle, err := fields.AddOwned(f)
			if err != nil {
				return nil, err
			}
			return OK(handle), nil
		}),
		bind("[method]fields.get", []component.TypeRef{borrow, str}, values, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return []component.Value{asValues(fields.Get(args[0]).Get(args[1].(string)))}, nil
		}),
		bind("[method]fields.has", []component.TypeRef{borrow, str}, boolean, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return []component.Value{len(fields.Get(args[0]).Get(args[1].(string))) != 0}, nil
		}),
		bind("[method]fields.set", []component.TypeRef{borrow, str, values}, status, update("set")),
		bind("[method]fields.delete", []component.TypeRef{borrow, str}, status, update("delete")),
		bind("[method]fields.append", []component.TypeRef{borrow, str, value}, status, update("append")),
		bind("[method]fields."+copyAll, []component.TypeRef{borrow}, entries, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			f := fields.Get(args[0])
			out := make([]component.Value, len(f.Entries))
			for i, field := range f.Entries {
				out[i] = []component.Value{field.Name, []byte(field.Value)}
			}
			return []component.Value{out}, nil
		}),
		bind("[method]fields.clone", []component.TypeRef{borrow}, own, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return fields.Add(fields.Get(args[0]).Clone(false))
		}),
	)
	if preview3 {
		opts = append(opts, bind("[method]fields.get-and-delete", []component.TypeRef{borrow, str}, t.Result(values, code), update("get-and-delete")))
	}
	return opts
}

// fieldText accepts the canonical list representation and the byte-slice
// representation used by typed Go hosts.
func fieldText(value component.Value) string {
	if data, ok := value.([]byte); ok {
		return string(data)
	}
	values := value.([]component.Value)
	bytes := make([]byte, len(values))
	for i, v := range values {
		bytes[i] = byte(v.(uint32))
	}
	return string(bytes)
}
