package socketnet

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

func interfaceIndex(name string) (uint32, error) {
	const flags = windows.GAA_FLAG_SKIP_UNICAST | windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	size := uint32(15000)
	for {
		buffer := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW && size > uint32(len(buffer)) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if size != 0 {
			for adapter := first; adapter != nil; adapter = adapter.Next {
				if windows.UTF16PtrToString(adapter.FriendlyName) == name && adapter.Ipv6IfIndex != 0 {
					return adapter.Ipv6IfIndex, nil
				}
			}
		}
		return 0, fmt.Errorf("no IPv6 interface named %q", name)
	}
}
