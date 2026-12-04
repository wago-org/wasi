package socketnet

type TCPOption uint8

const (
	KeepAlive TCPOption = iota
	KeepAliveIdle
	KeepAliveInterval
	KeepAliveCount
	HopLimit
	ReceiveBuffer
	SendBuffer
)

type TCPOptions interface {
	GetTCPOption(TCPOption, bool) (uint64, error)
	SetTCPOption(TCPOption, bool, uint64) error
}
