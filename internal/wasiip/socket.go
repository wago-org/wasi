package wasiip

import (
	"encoding/binary"
	"net/netip"
	"strconv"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
)

// Both WASI socket previews use the same discriminants and record layout.
func DecodeSocketAddress(value component.Value) netip.AddrPort {
	address := value.(component.VariantValue)
	fields := address.Payload.([]component.Value)
	port := uint16(fields[0].(uint32))
	if address.Disc == 0 {
		bytes := fields[1].([]component.Value)
		ip := netip.AddrFrom4([4]byte{byte(bytes[0].(uint32)), byte(bytes[1].(uint32)), byte(bytes[2].(uint32)), byte(bytes[3].(uint32))})
		return netip.AddrPortFrom(ip, port)
	}
	var bytes [16]byte
	for i, segment := range fields[2].([]component.Value) {
		binary.BigEndian.PutUint16(bytes[i*2:], uint16(segment.(uint32)))
	}
	ip := netip.AddrFrom16(bytes)
	if scope := fields[3].(uint32); scope != 0 {
		ip = ip.WithZone(strconv.FormatUint(uint64(scope), 10))
	}
	return netip.AddrPortFrom(ip, port)
}

func EncodeSocketAddress(addr netip.AddrPort) component.VariantValue {
	ip := addr.Addr().Unmap()
	tuple := AddressValue(ip)
	port := uint32(addr.Port())
	if ip.Is4() {
		return component.VariantValue{Payload: []component.Value{port, tuple.Payload}}
	}
	scope, _ := socketnet.IPv6ScopeID(ip.Zone())
	return component.VariantValue{Disc: 1, Payload: []component.Value{port, uint32(0), tuple.Payload, scope}}
}
