//go:build tinygo && (darwin || (linux && wasi_libcurl))

package httptls

/*
#include <stdlib.h>
#include "curl_abi.h"

static CURLcode configure(CURL *easy, const char *url, struct curl_slist *endpoint, const char *ca) {
	CURLcode rc;
	#define SET(option, value) if ((rc = curl_easy_setopt(easy, option, value)) != CURLE_OK) return rc
	SET(CURLOPT_URL, url);
	SET(CURLOPT_CONNECT_ONLY, 1L);
	SET(CURLOPT_CONNECT_TO, endpoint);
	SET(CURLOPT_PROXY, "");
	SET(CURLOPT_NOSIGNAL, 1L);
	SET(CURLOPT_HTTP_VERSION, (long)CURL_HTTP_VERSION_1_1);
	SET(CURLOPT_SSL_VERIFYPEER, 1L);
	SET(CURLOPT_SSL_VERIFYHOST, 2L);
	SET(CURLOPT_SSLVERSION, (long)CURL_SSLVERSION_TLSv1_2);
	if (*ca) { SET(CURLOPT_CAINFO, ca); }
	#undef SET
	return CURLE_OK;
}

static int connect_result(CURLM *multi, CURLcode *result) {
	int pending;
	CURLMsg *msg = curl_multi_info_read(multi, &pending);
	if (!msg || msg->msg != CURLMSG_DONE) return 0;
	*result = msg->data.result;
	return 1;
}

static int socket_details(CURL *easy, char **host, long *port) {
	curl_socket_t fd;
	if (curl_easy_getinfo(easy, CURLINFO_ACTIVESOCKET, &fd) != CURLE_OK ||
		curl_easy_getinfo(easy, CURLINFO_LOCAL_IP, host) != CURLE_OK ||
		curl_easy_getinfo(easy, CURLINFO_LOCAL_PORT, port) != CURLE_OK) return CURL_SOCKET_BAD;
	return fd;
}
*/
import "C"

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wago-org/wasi/internal/wasihttp"
)

const pollInterval = 10 * time.Millisecond

// Keep the ABI declarations available in vendored Go modules.
//
//go:embed curl_abi.h libwago-wasi-curl.tbd
var curlDeclarations embed.FS

var initialize = sync.OnceValue(func() error {
	return easyError(C.curl_global_init(C.CURL_GLOBAL_DEFAULT))
})

type connection struct {
	easy        *C.CURL
	multi       *C.CURLM
	endpoint    *C.struct_curl_slist
	added       bool
	fd          int
	local, peer netip.AddrPort

	mu                          sync.Mutex
	read, write                 sync.Mutex
	readDeadline, writeDeadline time.Time
	pollers                     int
	closed                      bool
}

// Dial verifies the certificate for host while connecting to the numeric peer.
// The caller selects peer using its own lookup and socket policy.
func Dial(ctx context.Context, host string, peer netip.AddrPort, caFile string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := initialize(); err != nil {
		return nil, err
	}

	// Construct the URL authority separately from the destination. The pinned
	// address must never change the certificate name or TLS server name.
	authority := net.JoinHostPort(host, strconv.Itoa(int(peer.Port())))
	target := url.URL{Scheme: "https", Host: authority}
	cURL := C.CString(target.String())
	defer C.free(unsafe.Pointer(cURL))
	dest := C.CString("::" + peer.String())
	defer C.free(unsafe.Pointer(dest))
	ca := C.CString(caFile)
	defer C.free(unsafe.Pointer(ca))

	conn := &connection{peer: peer}
	if err := conn.connect(ctx, cURL, dest, ca); err != nil {
		conn.close()
		return nil, err
	}
	return conn, nil
}

func (c *connection) connect(ctx context.Context, url, dest, ca *C.char) error {
	c.easy = C.curl_easy_init()
	c.multi = C.curl_multi_init()
	c.endpoint = C.curl_slist_append(nil, dest)
	if c.easy == nil || c.multi == nil || c.endpoint == nil {
		return errors.New("wasi HTTPS: cannot allocate TLS connection")
	}
	if err := easyError(C.configure(c.easy, url, c.endpoint, ca)); err != nil {
		return err
	}
	if err := multiError(C.curl_multi_add_handle(c.multi, c.easy)); err != nil {
		return err
	}
	c.added = true
	if err := c.handshake(ctx); err != nil {
		return err
	}
	var ip *C.char
	var port C.long
	c.fd = int(C.socket_details(c.easy, &ip, &port))
	if c.fd < 0 || ip == nil || port < 1 || port > 65535 {
		return errors.New("wasi HTTPS: no connected TLS socket")
	}
	addr, err := netip.ParseAddr(C.GoString(ip))
	if err != nil {
		return err
	}
	c.local = netip.AddrPortFrom(addr.Unmap(), uint16(port))
	return nil
}

func (c *connection) handshake(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var pending C.int
		rc := C.curl_multi_perform(c.multi, &pending)
		if rc == C.CURLM_CALL_MULTI_PERFORM {
			continue
		}
		if err := multiError(rc); err != nil {
			return err
		}
		var result C.CURLcode
		if C.connect_result(c.multi, &result) != 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			return easyError(result)
		}
		if pending == 0 {
			return errors.New("wasi HTTPS: missing TLS connection result")
		}
		before := time.Now()
		var ready C.int
		if err := multiError(C.curl_multi_wait(c.multi, nil, 0, C.int(pollInterval/time.Millisecond), &ready)); err != nil {
			return err
		}
		// A step with no attached descriptor can return immediately.
		if ready == 0 && time.Since(before) < time.Millisecond {
			time.Sleep(time.Millisecond)
		}
	}
}

func (c *connection) Read(b []byte) (int, error) {
	c.read.Lock()
	defer c.read.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	n, err := c.transfer(b, false)
	if n == 0 && err == nil {
		err = io.EOF
	}
	return n, err
}

func (c *connection) Write(b []byte) (int, error) {
	c.write.Lock()
	defer c.write.Unlock()
	total := 0
	for len(b) != 0 {
		n, err := c.transfer(b, true)
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
		b = b[n:]
	}
	return total, nil
}

func (c *connection) transfer(b []byte, write bool) (int, error) {
	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return 0, net.ErrClosed
		}
		wait := pollInterval
		deadline := c.readDeadline
		if write {
			deadline = c.writeDeadline
		}
		if !deadline.IsZero() {
			wait = min(wait, time.Until(deadline))
			if wait <= 0 {
				c.mu.Unlock()
				return 0, os.ErrDeadlineExceeded
			}
		}

		var n C.size_t
		var status C.CURLcode
		if write {
			status = C.curl_easy_send(c.easy, unsafe.Pointer(&b[0]), C.size_t(len(b)), &n)
		} else {
			status = C.curl_easy_recv(c.easy, unsafe.Pointer(&b[0]), C.size_t(len(b)), &n)
		}
		if status != C.CURLE_AGAIN {
			c.mu.Unlock()
			return int(n), easyError(status)
		}
		// Keep the descriptor alive without holding the libcurl mutex across
		// poll. The opposite direction can continue streaming on the handle.
		c.pollers++
		fd := c.fd
		c.mu.Unlock()
		err := pollSocket(fd, write, int((wait+time.Millisecond-1)/time.Millisecond))
		c.mu.Lock()
		c.pollers--
		if c.closed && c.pollers == 0 {
			c.close()
		}
		c.mu.Unlock()
		if err != nil && !errors.Is(err, syscall.EINTR) {
			return 0, err
		}
	}
}

func (c *connection) LocalAddr() net.Addr  { return net.TCPAddrFromAddrPort(c.local) }
func (c *connection) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.peer) }

func (c *connection) SetDeadline(deadline time.Time) error {
	return c.setDeadline(deadline, true, true)
}
func (c *connection) SetReadDeadline(deadline time.Time) error {
	return c.setDeadline(deadline, true, false)
}
func (c *connection) SetWriteDeadline(deadline time.Time) error {
	return c.setDeadline(deadline, false, true)
}

func (c *connection) setDeadline(deadline time.Time, read, write bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	if read {
		c.readDeadline = deadline
	}
	if write {
		c.writeDeadline = deadline
	}
	return nil
}

func (c *connection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	c.closed = true
	if c.pollers == 0 {
		c.close()
	}
	return nil
}

func (c *connection) close() {
	if c.added {
		C.curl_multi_remove_handle(c.multi, c.easy)
	}
	if c.easy != nil {
		C.curl_easy_cleanup(c.easy)
		c.easy = nil
	}
	if c.multi != nil {
		C.curl_multi_cleanup(c.multi)
	}
	if c.endpoint != nil {
		C.curl_slist_free_all(c.endpoint)
	}
}

func easyError(status C.CURLcode) error {
	switch status {
	case C.CURLE_OK:
		return nil
	case C.CURLE_OPERATION_TIMEDOUT:
		return os.ErrDeadlineExceeded
	case C.CURLE_COULDNT_CONNECT:
		return fmt.Errorf("wasi HTTPS: %s: %w", C.GoString(C.curl_easy_strerror(status)), syscall.ECONNREFUSED)
	case C.CURLE_SEND_ERROR, C.CURLE_RECV_ERROR:
		return fmt.Errorf("wasi HTTPS: %s: %w", C.GoString(C.curl_easy_strerror(status)), syscall.ECONNRESET)
	case C.CURLE_PEER_FAILED_VERIFICATION:
		return wasihttp.ErrTLSCertificate
	case C.CURLE_SSL_CONNECT_ERROR:
		return fmt.Errorf("%w: %s", wasihttp.ErrTLSProtocol, C.GoString(C.curl_easy_strerror(status)))
	default:
		return errors.New("wasi HTTPS: " + C.GoString(C.curl_easy_strerror(status)))
	}
}

func multiError(status C.CURLMcode) error {
	if status == C.CURLM_OK {
		return nil
	}
	return errors.New("wasi HTTPS: " + C.GoString(C.curl_multi_strerror(status)))
}
