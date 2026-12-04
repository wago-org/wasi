// Package wasiip implements shared WASI name resolution and address conversion.
package wasiip

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"os"
	"strings"

	component "github.com/wago-org/component-model"
	"golang.org/x/net/idna"
)

type Failure uint32

const (
	Success Failure = iota
	AccessDenied
	InvalidArgument
	Unresolvable
	TemporaryFailure
	PermanentFailure
)

var dnsName = idna.New(idna.MapForLookup(), idna.StrictDomainName(true), idna.VerifyDNSLength(true), idna.BidiRule())

type Name struct {
	domain  string
	literal netip.Addr
}

// Parse validates a host name and converts it to its lookup representation.
func Parse(name string) (Name, Failure) {
	if literal, err := netip.ParseAddr(name); err == nil && literal.Zone() == "" {
		return Name{literal: literal.Unmap()}, Success
	}
	if name == "" || len(name) > 1024 || strings.ContainsAny(name, ":[]%") {
		return Name{}, InvalidArgument
	}
	domain, err := dnsName.ToASCII(name)
	if err != nil || domain == "." {
		return Name{}, InvalidArgument
	}
	return Name{domain: domain}, Success
}

// Resolve uses the deployment's resolver. Numeric IP addresses are handled locally
// after the deployment has enabled the lookup capability.
func Resolve(ctx context.Context, resolve func(context.Context, string) ([]netip.Addr, error), name string) ([]netip.Addr, Failure) {
	if resolve == nil {
		return nil, AccessDenied
	}
	parsed, failure := Parse(name)
	if failure != Success {
		return nil, failure
	}
	return parsed.Resolve(ctx, resolve)
}

func (n Name) Resolve(ctx context.Context, resolve func(context.Context, string) ([]netip.Addr, error)) ([]netip.Addr, Failure) {
	if n.literal.IsValid() {
		return []netip.Addr{n.literal}, Success
	}
	addresses, err := resolve(ctx, n.domain)
	if err != nil {
		dns, _ := DNSStatus(err)
		switch {
		case errors.Is(err, os.ErrPermission):
			return nil, AccessDenied
		case dns == Unresolvable:
			return nil, Unresolvable
		case errors.Is(err, context.DeadlineExceeded) || dns == TemporaryFailure:
			return nil, TemporaryFailure
		default:
			return nil, PermanentFailure
		}
	}
	resolved := make([]netip.Addr, 0, len(addresses))
	for _, ip := range addresses {
		if ip.IsValid() && ip.Zone() == "" {
			resolved = append(resolved, ip.Unmap())
		}
	}
	if len(resolved) == 0 {
		return nil, Unresolvable
	}
	return resolved, Success
}

// AddressValue encodes the ip-address variant shared by Preview 2 and 3.
func AddressValue(addr netip.Addr) component.VariantValue {
	if addr.Is4() {
		b := addr.As4()
		return component.VariantValue{Payload: []component.Value{uint32(b[0]), uint32(b[1]), uint32(b[2]), uint32(b[3])}}
	}
	b := addr.As16()
	fields := make([]component.Value, 8)
	for i := range fields {
		fields[i] = uint32(binary.BigEndian.Uint16(b[i*2:]))
	}
	return component.VariantValue{Disc: 1, Payload: fields}
}
