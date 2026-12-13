package daemon

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DialThroughProxy 通过指定上游代理（HTTP/HTTPS CONNECT、SOCKS5 或空字符串直连）拨号目标主机与端口。
func DialThroughProxy(ctx context.Context, proxyURL, targetHost string, targetPort uint16) (net.Conn, error) {
	proxyURL = strings.TrimSpace(proxyURL)
	targetAddr := net.JoinHostPort(targetHost, strconv.Itoa(int(targetPort)))
	dialer := &net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}
	if proxyURL == "" || strings.EqualFold(proxyURL, "direct") || strings.EqualFold(proxyURL, "noproxy") {
		return dialer.DialContext(ctx, "tcp", targetAddr)
	}

	if !strings.Contains(proxyURL, "://") {
		proxyURL = "http://" + proxyURL
	}
	parsed, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("parse proxy URL: %w", err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
		return dialHTTPConnect(ctx, dialer, parsed, targetAddr)
	case "socks5", "socks5h":
		return dialSOCKS5(ctx, dialer, parsed, targetHost, targetPort)
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", parsed.Scheme)
	}
}

func dialHTTPConnect(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, targetAddr string) (net.Conn, error) {
	conn, err := dialer.DialContext(ctx, "tcp", proxyURL.Host)
	if err != nil {
		return nil, fmt.Errorf("connect HTTP proxy %s: %w", proxyURL.Host, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	var builder strings.Builder
	builder.WriteString("CONNECT ")
	builder.WriteString(targetAddr)
	builder.WriteString(" HTTP/1.1\r\nHost: ")
	builder.WriteString(targetAddr)
	builder.WriteString("\r\nProxy-Connection: Keep-Alive\r\n")
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		cred := proxyURL.User.Username() + ":" + password
		builder.WriteString("Proxy-Authorization: Basic ")
		builder.WriteString(base64.StdEncoding.EncodeToString([]byte(cred)))
		builder.WriteString("\r\n")
	}
	builder.WriteString("\r\n")

	if _, err := io.WriteString(conn, builder.String()); err != nil {
		conn.Close()
		return nil, fmt.Errorf("write HTTP CONNECT: %w", err)
	}

	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read HTTP CONNECT response: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("HTTP proxy rejected CONNECT %s: %s", targetAddr, resp.Status)
	}
	_ = conn.SetDeadline(time.Time{})

	// 若 bufio 预读了上游发来的额外字节，通过包装 Conn 无损透传
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

func dialSOCKS5(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, targetHost string, targetPort uint16) (net.Conn, error) {
	conn, err := dialer.DialContext(ctx, "tcp", proxyURL.Host)
	if err != nil {
		return nil, fmt.Errorf("connect SOCKS5 proxy %s: %w", proxyURL.Host, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	hasAuth := proxyURL.User != nil && proxyURL.User.Username() != ""
	methods := []byte{0x05, 0x01, 0x00}
	if hasAuth {
		methods = []byte{0x05, 0x02, 0x00, 0x02}
	}
	if _, err := conn.Write(methods); err != nil {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 greeting write: %w", err)
	}

	var greetResp [2]byte
	if _, err := io.ReadFull(conn, greetResp[:]); err != nil {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 greeting read: %w", err)
	}
	if greetResp[0] != 0x05 {
		conn.Close()
		return nil, fmt.Errorf("invalid SOCKS5 version %d", greetResp[0])
	}
	if greetResp[1] == 0xFF {
		conn.Close()
		return nil, errors.New("SOCKS5 proxy rejected authentication methods")
	}
	if greetResp[1] == 0x02 {
		if !hasAuth {
			conn.Close()
			return nil, errors.New("SOCKS5 proxy requires username/password")
		}
		user := proxyURL.User.Username()
		pass, _ := proxyURL.User.Password()
		if len(user) > 255 || len(pass) > 255 {
			conn.Close()
			return nil, errors.New("SOCKS5 credentials too long")
		}
		authBuf := make([]byte, 0, 3+len(user)+len(pass))
		authBuf = append(authBuf, 0x01, byte(len(user)))
		authBuf = append(authBuf, user...)
		authBuf = append(authBuf, byte(len(pass)))
		authBuf = append(authBuf, pass...)
		if _, err := conn.Write(authBuf); err != nil {
			conn.Close()
			return nil, fmt.Errorf("SOCKS5 auth write: %w", err)
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			conn.Close()
			return nil, fmt.Errorf("SOCKS5 auth read: %w", err)
		}
		if authResp[1] != 0x00 {
			conn.Close()
			return nil, errors.New("SOCKS5 authentication failed")
		}
	}

	// 构造 CONNECT 请求：纯 IP 走 IPv4/IPv6，域名走 ATYP=0x03 交给代理远程解析
	req := make([]byte, 0, 7+len(targetHost))
	req = append(req, 0x05, 0x01, 0x00)
	if ip := net.ParseIP(targetHost); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(targetHost) > 255 {
			conn.Close()
			return nil, errors.New("SOCKS5 domain name too long")
		}
		req = append(req, 0x03, byte(len(targetHost)))
		req = append(req, targetHost...)
	}
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], targetPort)
	req = append(req, portBytes[:]...)

	if _, err := conn.Write(req); err != nil {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 connect write: %w", err)
	}

	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 connect read: %w", err)
	}
	if head[0] != 0x05 || head[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 connect failed (reply=0x%02x)", head[1])
	}
	switch head[3] {
	case 0x01:
		var skip [6]byte
		_, err = io.ReadFull(conn, skip[:])
	case 0x04:
		var skip [18]byte
		_, err = io.ReadFull(conn, skip[:])
	case 0x03:
		var ln [1]byte
		if _, err = io.ReadFull(conn, ln[:]); err == nil {
			skip := make([]byte, int(ln[0])+2)
			_, err = io.ReadFull(conn, skip)
		}
	default:
		err = fmt.Errorf("unknown SOCKS5 ATYP 0x%02x", head[3])
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 connect tail read: %w", err)
	}

	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}

// ProxyTestResult 描述一次代理连通性测试的结果。
type ProxyTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMs int64  `json:"latencyMs"`
	Target    string `json:"target"`
	Error     string `json:"error,omitempty"`
}

// TestProxyConnectivity 验证上游代理是否可达并能正常完成到指定目标的隧道握手。
func TestProxyConnectivity(ctx context.Context, proxyURL, probeHost string, probePort uint16) ProxyTestResult {
	if strings.TrimSpace(probeHost) == "" {
		probeHost = "www.msftconnecttest.com"
	}
	if probePort == 0 {
		probePort = 80
	}
	target := net.JoinHostPort(probeHost, strconv.Itoa(int(probePort)))
	start := time.Now()
	testCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	conn, err := DialThroughProxy(testCtx, proxyURL, probeHost, probePort)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return ProxyTestResult{OK: false, LatencyMs: latency, Target: target, Error: err.Error()}
	}
	conn.Close()
	return ProxyTestResult{OK: true, LatencyMs: latency, Target: target}
}
