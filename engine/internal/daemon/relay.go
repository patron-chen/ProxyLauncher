package daemon

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

var relayHeaderMagic = [4]byte{'C', 'P', 'L', '1'}

type relayRouteHeader struct {
	SessionID  string
	PID        uint32
	AddrType   byte
	RawIP      net.IP
	Port       uint16
}

// TCPRelay 是常驻 Go 引擎的本地透明 TCP 转发服务，按 SessionID 路由到不同上游代理。
type TCPRelay struct {
	listener net.Listener
	manager  *SessionManager
	wg       sync.WaitGroup
	closed   atomic.Bool
}

func NewTCPRelay(manager *SessionManager) (*TCPRelay, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen local TCP relay: %w", err)
	}
	relay := &TCPRelay{
		listener: ln,
		manager:  manager,
	}
	relay.wg.Add(1)
	go relay.acceptLoop()
	return relay, nil
}

func (r *TCPRelay) Port() uint16 {
	return uint16(r.listener.Addr().(*net.TCPAddr).Port)
}

func (r *TCPRelay) Close() error {
	r.closed.Store(true)
	err := r.listener.Close()
	r.wg.Wait()
	return err
}

func (r *TCPRelay) acceptLoop() {
	defer r.wg.Done()
	for {
		conn, err := r.listener.Accept()
		if err != nil {
			if r.closed.Load() {
				return
			}
			continue
		}
		r.wg.Add(1)
		go func(c net.Conn) {
			defer r.wg.Done()
			r.handleConn(c)
		}(conn)
	}
}

func readRelayHeader(conn net.Conn) (relayRouteHeader, error) {
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	defer conn.SetReadDeadline(time.Time{})

	var magic [4]byte
	if _, err := io.ReadFull(conn, magic[:]); err != nil {
		return relayRouteHeader{}, err
	}
	if magic != relayHeaderMagic {
		return relayRouteHeader{}, fmt.Errorf("unexpected relay magic %q", string(magic[:]))
	}

	var sidLen [1]byte
	if _, err := io.ReadFull(conn, sidLen[:]); err != nil {
		return relayRouteHeader{}, err
	}
	sidBuf := make([]byte, sidLen[0])
	if len(sidBuf) > 0 {
		if _, err := io.ReadFull(conn, sidBuf); err != nil {
			return relayRouteHeader{}, err
		}
	}

	var pidAndType [5]byte
	if _, err := io.ReadFull(conn, pidAndType[:]); err != nil {
		return relayRouteHeader{}, err
	}
	pid := binary.BigEndian.Uint32(pidAndType[0:4])
	addrType := pidAndType[4]

	var ip net.IP
	switch addrType {
	case 0x01:
		var raw [4]byte
		if _, err := io.ReadFull(conn, raw[:]); err != nil {
			return relayRouteHeader{}, err
		}
		ip = net.IPv4(raw[0], raw[1], raw[2], raw[3])
	case 0x04:
		var raw [16]byte
		if _, err := io.ReadFull(conn, raw[:]); err != nil {
			return relayRouteHeader{}, err
		}
		ip = make(net.IP, 16)
		copy(ip, raw[:])
	default:
		return relayRouteHeader{}, fmt.Errorf("unsupported relay address type 0x%02x", addrType)
	}

	var portBuf [2]byte
	if _, err := io.ReadFull(conn, portBuf[:]); err != nil {
		return relayRouteHeader{}, err
	}
	return relayRouteHeader{
		SessionID: string(sidBuf),
		PID:       pid,
		AddrType:  addrType,
		RawIP:     ip,
		Port:      binary.BigEndian.Uint16(portBuf[:]),
	}, nil
}

func (r *TCPRelay) handleConn(client net.Conn) {
	defer client.Close()

	header, err := readRelayHeader(client)
	if err != nil {
		r.manager.EmitLog("warn", "relay", 0, "", fmt.Sprintf("invalid relay handshake: %v", err))
		return
	}

	session, ok := r.manager.GetSession(header.SessionID)
	if !ok {
		r.manager.EmitLog("warn", "relay", header.PID, header.SessionID, "unknown session ID")
		return
	}

	// 将 FakeIP 还原为真实域名交给上游代理执行远程 DNS 解析
	targetHost := header.RawIP.String()
	isFakeIP := false
	if ip4 := header.RawIP.To4(); ip4 != nil {
		ipUint := binary.BigEndian.Uint32(ip4)
		if domain, found := session.FakeIP.Lookup(ipUint); found {
			targetHost = domain
			isFakeIP = true
		}
	}

	start := time.Now()
	session.AddConnection(header.PID, 1)
	defer session.AddConnection(header.PID, -1)

	dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	upstream, err := DialThroughProxy(dialCtx, session.Config.Proxy, targetHost, header.Port)
	cancel()
	if err != nil {
		r.manager.EmitLog("error", "tcp", header.PID, session.ID,
			fmt.Sprintf("CONNECT %s:%d via %s failed (%dms): %v",
				targetHost, header.Port, displayProxy(session.Config.Proxy), time.Since(start).Milliseconds(), err))
		return
	}
	defer upstream.Close()

	modeTag := "ip"
	if isFakeIP {
		modeTag = "fakeip"
	}
	r.manager.EmitLog("info", "tcp", header.PID, session.ID,
		fmt.Sprintf("CONNECT %s:%d (%s) via %s (%dms)",
			targetHost, header.Port, modeTag, displayProxy(session.Config.Proxy), time.Since(start).Milliseconds()))

	// 双向零拷贝转发并在单侧 EOF 时正确半关闭对端
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		n, _ := io.Copy(upstream, client)
		session.AddBytes(n, 0)
		if tcp, ok := upstream.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		n, _ := io.Copy(client, upstream)
		session.AddBytes(0, n)
		if tcp, ok := client.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	wg.Wait()
}

func displayProxy(proxy string) string {
	if proxy == "" {
		return "DIRECT"
	}
	return proxy
}
