package daemon

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFakeIPPoolAllocateLookupAndValidation(t *testing.T) {
	if _, _, err := ParseFakeIPCIDR("127.0.0.0/24"); err == nil {
		t.Fatal("expected 127.0.0.0/24 to be rejected")
	}
	if _, _, err := ParseFakeIPCIDR("224.0.0.0/16"); err == nil {
		t.Fatal("expected multicast range to be rejected")
	}
	if _, _, err := ParseFakeIPCIDR("198.18.0.0/30"); err == nil {
		t.Fatal("expected prefix > /28 to be rejected")
	}

	pool, err := NewFakeIPPool("198.19.7.128/28")
	if err != nil {
		t.Fatalf("NewFakeIPPool failed: %v", err)
	}
	ip1 := pool.Allocate("Example.COM.")
	ip2 := pool.Allocate("example.com")
	if !ip1.Equal(ip2) {
		t.Fatalf("expected same FakeIP for normalized host: %v vs %v", ip1, ip2)
	}
	host, ok := pool.Lookup(binary.BigEndian.Uint32(ip1.To4()))
	if !ok || host != "example.com" {
		t.Fatalf("Lookup(%v) = (%q, %v), want example.com", ip1, host, ok)
	}

	// 填满 /28 池验证 FIFO 淘汰不崩溃
	for i := 0; i < 20; i++ {
		ip := pool.Allocate(fmt.Sprintf("host-%d.test", i))
		if !pool.ContainsIPv4(binary.BigEndian.Uint32(ip.To4())) {
			t.Fatalf("allocated IP %v outside CIDR", ip)
		}
	}
}

func startEchoServer(t *testing.T, tag string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 256)
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				_, _ = conn.Write([]byte(tag + ":" + string(buf[:n])))
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func startMockHTTPConnectProxy(t *testing.T, rewriteTo string, seenTargets chan<- string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				br := bufio.NewReader(conn)
				req, err := http.ReadRequest(br)
				if err != nil {
					return
				}
				seenTargets <- req.Host
				upstream, err := net.Dial("tcp4", rewriteTo)
				if err != nil {
					_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer upstream.Close()
				_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go io.Copy(upstream, br)
				_, _ = io.Copy(conn, upstream)
			}(c)
		}
	}()
	return "http://" + ln.Addr().String(), func() { _ = ln.Close() }
}

func startMockSOCKS5Proxy(t *testing.T, rewriteTo string, seenTargets chan<- string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var head [2]byte
				if _, err := io.ReadFull(conn, head[:]); err != nil {
					return
				}
				methods := make([]byte, head[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				_, _ = conn.Write([]byte{0x05, 0x00})

				var reqHead [4]byte
				if _, err := io.ReadFull(conn, reqHead[:]); err != nil {
					return
				}
				var host string
				switch reqHead[3] {
				case 0x01:
					var ip [4]byte
					_, _ = io.ReadFull(conn, ip[:])
					host = net.IP(ip[:]).String()
				case 0x03:
					var l [1]byte
					_, _ = io.ReadFull(conn, l[:])
					dom := make([]byte, l[0])
					_, _ = io.ReadFull(conn, dom)
					host = string(dom)
				}
				var portBuf [2]byte
				_, _ = io.ReadFull(conn, portBuf[:])
				port := binary.BigEndian.Uint16(portBuf[:])
				seenTargets <- fmt.Sprintf("%s:%d", host, port)

				upstream, err := net.Dial("tcp4", rewriteTo)
				if err != nil {
					return
				}
				defer upstream.Close()
				_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
				go io.Copy(upstream, conn)
				_, _ = io.Copy(conn, upstream)
			}(c)
		}
	}()
	return "socks5://" + ln.Addr().String(), func() { _ = ln.Close() }
}

func sendViaRelay(t *testing.T, relayPort uint16, sessionID string, fakeIP net.IP, dstPort uint16, payload string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", relayPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	header := make([]byte, 0, 64)
	header = append(header, 'C', 'P', 'L', '1', byte(len(sessionID)))
	header = append(header, sessionID...)
	var pid [4]byte
	binary.BigEndian.PutUint32(pid[:], 12345)
	header = append(header, pid[:]...)
	header = append(header, 0x01)
	header = append(header, fakeIP.To4()...)
	var port [2]byte
	binary.BigEndian.PutUint16(port[:], dstPort)
	header = append(header, port[:]...)

	if _, err := conn.Write(append(header, []byte(payload)...)); err != nil {
		t.Fatalf("write relay payload: %v", err)
	}
	resp := make([]byte, 256)
	n, err := conn.Read(resp)
	if err != nil {
		t.Fatalf("read relay response: %v", err)
	}
	return string(resp[:n])
}

func TestTCPRelayMultiSessionIsolationAndProxyTester(t *testing.T) {
	echoA, stopEchoA := startEchoServer(t, "ECHO-HTTP")
	defer stopEchoA()
	echoB, stopEchoB := startEchoServer(t, "ECHO-SOCKS5")
	defer stopEchoB()

	seenHTTP := make(chan string, 4)
	seenSOCKS := make(chan string, 4)
	httpProxyURL, stopHTTP := startMockHTTPConnectProxy(t, echoA, seenHTTP)
	defer stopHTTP()
	socksProxyURL, stopSOCKS := startMockSOCKS5Proxy(t, echoB, seenSOCKS)
	defer stopSOCKS()

	// 验证代理连通性测试器
	httpTest := TestProxyConnectivity(context.Background(), httpProxyURL, "probe.http.local", 443)
	if !httpTest.OK {
		t.Fatalf("expected HTTP proxy test OK, got: %+v", httpTest)
	}
	<-seenHTTP

	socksTest := TestProxyConnectivity(context.Background(), socksProxyURL, "probe.socks.local", 443)
	if !socksTest.OK {
		t.Fatalf("expected SOCKS5 proxy test OK, got: %+v", socksTest)
	}
	<-seenSOCKS

	// 启动本地 TCP 中继并创建两个隔离 Session
	mgr := NewSessionManager()
	relay, err := NewTCPRelay(mgr)
	if err != nil {
		t.Fatalf("NewTCPRelay: %v", err)
	}
	defer relay.Close()

	sessHTTP, err := mgr.CreateSession(SessionConfig{Proxy: httpProxyURL, RemoteDnsFakeIP: true})
	if err != nil {
		t.Fatal(err)
	}
	sessSOCKS, err := mgr.CreateSession(SessionConfig{Proxy: socksProxyURL, RemoteDnsFakeIP: true})
	if err != nil {
		t.Fatal(err)
	}

	fakeA := sessHTTP.FakeIP.Allocate("api.openai.com")
	fakeB := sessSOCKS.FakeIP.Allocate("api.anthropic.com")

	gotA := sendViaRelay(t, relay.Port(), sessHTTP.ID, fakeA, 443, "hello-a")
	if gotA != "ECHO-HTTP:hello-a" {
		t.Fatalf("HTTP session response = %q, want ECHO-HTTP:hello-a", gotA)
	}
	if target := <-seenHTTP; !strings.EqualFold(target, "api.openai.com:443") {
		t.Fatalf("HTTP proxy received target %q, want api.openai.com:443", target)
	}

	gotB := sendViaRelay(t, relay.Port(), sessSOCKS.ID, fakeB, 443, "hello-b")
	if gotB != "ECHO-SOCKS5:hello-b" {
		t.Fatalf("SOCKS5 session response = %q, want ECHO-SOCKS5:hello-b", gotB)
	}
	if target := <-seenSOCKS; !strings.EqualFold(target, "api.anthropic.com:443") {
		t.Fatalf("SOCKS5 proxy received target %q, want api.anthropic.com:443", target)
	}
}

func TestNativeTransparentProxyE2E(t *testing.T) {
	engineRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	probeExe := filepath.Join(engineRoot, "native", "build", "spoof-probe.exe")
	if _, err := os.Stat(probeExe); err != nil {
		t.Skip("spoof-probe.exe not built yet; skipping native E2E")
	}
	// 切换工作目录至 engine 根目录，使 ResolveHookAssets 直接定位刚构建的 x64/x86 DLL 与注入器
	prevDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(engineRoot); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prevDir) })

	echoAddr, stopEcho := startEchoServer(t, "NATIVE-SOCKS5")
	defer stopEcho()
	seen := make(chan string, 4)
	socksURL, stopSocks := startMockSOCKS5Proxy(t, echoAddr, seen)
	defer stopSocks()

	srv, err := NewServer(nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	go func() { _ = srv.Serve() }()
	defer srv.Shutdown()

	resultPath := filepath.Join(t.TempDir(), "net-probe.json")
	cfg := SessionConfig{
		AppName:              "probe",
		Executable:           probeExe,
		ProxyMode:            "transparent",
		Proxy:                socksURL,
		StrictChildInjection: true,
		RemoteDnsFakeIP:      true,
		BlockUDP:             true,
		BlockIPv6:            true,
		Arguments:            []string{"--net-probe", "e2e.transparent.test", "8443", "--result", resultPath},
	}
	sess, err := srv.manager.CreateSession(cfg)
	if err != nil {
		t.Fatal(err)
	}

	hs := srv.Handshake()
	if _, err := LaunchTransparentExecutable(cfg, sess, hs.ControlAddr, hs.Token, hs.RelayPort, srv.manager); err != nil {
		t.Fatalf("LaunchTransparentExecutable: %v", err)
	}

	var report struct {
		ResolvedIP string `json:"resolvedIp"`
		PeerIP     string `json:"peerIp"`
		TCPReply   string `json:"tcpReply"`
		TCPErr     int    `json:"tcpErr"`
		UDPErr     int    `json:"udpErr"`
		IPv6Err    int    `json:"ipv6Err"`
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, readErr := os.ReadFile(resultPath); readErr == nil && len(data) > 0 {
			if jsonErr := json.Unmarshal(data, &report); jsonErr == nil {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if report.TCPReply != "NATIVE-SOCKS5:ping-transparent" {
		t.Fatalf("native transparent proxy failed: %+v", report)
	}
	if !strings.HasPrefix(report.ResolvedIP, "198.18.") {
		t.Fatalf("expected FakeIP 198.18.x.x, got %q", report.ResolvedIP)
	}
	if report.PeerIP != report.ResolvedIP {
		t.Fatalf("getpeername mismatch: peer=%q resolved=%q", report.PeerIP, report.ResolvedIP)
	}
	if report.UDPErr != 10013 { // WSAEACCES
		t.Fatalf("expected UDP blocked with WSAEACCES (10013), got %d", report.UDPErr)
	}
	if report.IPv6Err != 10065 { // WSAEHOSTUNREACH
		t.Fatalf("expected IPv6 blocked with WSAEHOSTUNREACH (10065), got %d", report.IPv6Err)
	}
	select {
	case target := <-seen:
		if !strings.EqualFold(target, "e2e.transparent.test:8443") {
			t.Fatalf("SOCKS5 proxy got %q, want e2e.transparent.test:8443", target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SOCKS5 proxy target")
	}
}
