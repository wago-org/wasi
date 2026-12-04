// Package wasihttp shares HTTP validation and field handling across WASI previews.
package wasihttp

import (
	"net/http"
	"sort"
	"strings"

	"golang.org/x/net/http/httpguts"
)

const MaxFieldBytes = 64 << 10

type Field struct {
	Name, Value string
}

type FieldError uint32

const (
	InvalidSyntax FieldError = iota
	Forbidden
	Immutable
	SizeExceeded
)

// Fields keeps the original key spelling and wire order. Lookup and mutation
// compare names without regard to their ASCII casing.
type Fields struct {
	Entries   []Field
	Immutable bool
	names     map[string]string
	size      int
}

func FromHTTP(header http.Header) *Fields {
	fields := &Fields{Immutable: true, names: make(map[string]string, len(header))}
	keys := make([]string, 0, len(header))
	for key := range header {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fields.names[strings.ToLower(key)] = key
		for _, value := range header[key] {
			fields.Entries = append(fields.Entries, Field{key, value})
			fields.size += len(key) + len(value)
		}
	}
	return fields
}

func (f *Fields) HTTP() http.Header {
	header := make(http.Header)
	for _, field := range f.Entries {
		header.Add(field.Name, field.Value)
	}
	return header
}

func (f *Fields) Clone(immutable bool) *Fields {
	clone := &Fields{
		Entries: append([]Field(nil), f.Entries...), Immutable: immutable, size: f.size,
	}
	if len(f.names) != 0 {
		clone.names = make(map[string]string, len(f.names))
		for key, name := range f.names {
			clone.names[key] = name
		}
	}
	return clone
}

func (f *Fields) Get(name string) []string {
	var values []string
	for _, field := range f.Entries {
		if strings.EqualFold(name, field.Name) {
			values = append(values, field.Value)
		}
	}
	return values
}

// Change appends new values or replaces all entries for a name. Passing no
// values in replace mode deletes that name. An error leaves the set intact.
func (f *Fields) Change(name string, values []string, replace bool) (FieldError, bool) {
	if f.Immutable {
		return Immutable, false
	}
	if !httpguts.ValidHeaderFieldName(name) {
		return InvalidSyntax, false
	}
	key := strings.ToLower(name)
	switch key {
	case "connection", "host", "http2-settings", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"proxy-connection", "te", "transfer-encoding", "upgrade":
		return Forbidden, false
	}
	size := f.size
	if replace {
		for _, field := range f.Entries {
			if strings.EqualFold(field.Name, name) {
				size -= len(field.Name) + len(field.Value)
			}
		}
	}
	for _, value := range values {
		if !httpguts.ValidHeaderFieldValue(value) {
			return InvalidSyntax, false
		}
		if len(name) > MaxFieldBytes-size || len(value) > MaxFieldBytes-size-len(name) {
			return SizeExceeded, false
		}
		size += len(name) + len(value)
	}
	if replace {
		n := 0
		for _, field := range f.Entries {
			if !strings.EqualFold(field.Name, name) {
				f.Entries[n] = field
				n++
			}
		}
		clear(f.Entries[n:])
		f.Entries = f.Entries[:n]
	}
	if len(values) == 0 {
		if replace {
			delete(f.names, key)
		}
	} else if existing, ok := f.names[key]; ok && !replace {
		name = existing
	} else {
		if f.names == nil {
			f.names = make(map[string]string)
		}
		f.names[key] = name
	}
	for _, value := range values {
		f.Entries = append(f.Entries, Field{name, value})
	}
	f.size = size
	return 0, true
}
