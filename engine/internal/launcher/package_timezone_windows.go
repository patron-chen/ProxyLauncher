//go:build windows

package launcher

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type timezoneMessage struct {
	ID      int             `json:"id"`
	Method  string          `json:"method"`
	Session string          `json:"sessionId"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func packageTimezoneCommand(command []string, timezone string) ([]string, int, error) {
	if timezone == "" {
		return command, 0, nil
	}
	for _, arg := range command[1:] {
		if strings.HasPrefix(arg, "--remote-debugging-") {
			return nil, 0, fmt.Errorf("packaged timezone emulation cannot share user remote-debugging arguments")
		}
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return nil, 0, err
	}
	return append(command, "--remote-debugging-address=127.0.0.1", "--remote-debugging-port="+strconv.Itoa(port)), port, nil
}

// Keep the browser connection alive: future windows and frames need their own override.
func maintainPackageTimezone(port int, timezone, language string, ready func() error, exited <-chan struct{}) error {
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/json/version"
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(packageStartupTimeout)
	var socketURL string
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return fmt.Errorf("application exited before timezone emulation connected")
		default:
		}
		resp, err := client.Get(endpoint)
		if err == nil {
			var metadata struct {
				URL string `json:"webSocketDebuggerUrl"`
			}
			err = json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1024*1024)).Decode(&metadata)
			resp.Body.Close()
			if err == nil && metadata.URL != "" {
				socketURL = metadata.URL
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	parsed, err := url.Parse(socketURL)
	if err != nil || parsed.Scheme != "ws" || parsed.Host != "127.0.0.1:"+strconv.Itoa(port) {
		return fmt.Errorf("no valid local browser debugger endpoint")
	}
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second, Proxy: nil}
	conn, _, err := dialer.Dial(socketURL, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(1024 * 1024)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-exited:
			_ = conn.Close()
		case <-stop:
		}
	}()
	if err := conn.SetReadDeadline(deadline); err != nil {
		return err
	}
	seq := 0
	type pendingCommand struct{ method, session string }
	pending := map[int]pendingCommand{}
	send := func(method, session string, params any) error {
		seq++
		pending[seq] = pendingCommand{method, session}
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		return conn.WriteJSON(map[string]any{"id": seq, "method": method, "sessionId": session, "params": params})
	}
	if err := send("Target.setAutoAttach", "", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}); err != nil {
		return err
	}
	confirmed := false
	detached := map[string]bool{}
	for {
		var message timezoneMessage
		if err := conn.ReadJSON(&message); err != nil {
			select {
			case <-exited:
				return nil
			default:
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() && !confirmed {
					return fmt.Errorf("page timezone emulation timed out (%w)", err)
				}
				return err
			}
		}
		if message.Method == "Target.detachedFromTarget" {
			var params struct {
				Session string `json:"sessionId"`
			}
			if err := json.Unmarshal(message.Params, &params); err != nil {
				return err
			}
			detached[params.Session] = true
		}
		if message.Method == "Target.attachedToTarget" {
			var attached struct {
				Session string `json:"sessionId"`
				Info    struct {
					Type string `json:"type"`
				} `json:"targetInfo"`
			}
			if err := json.Unmarshal(message.Params, &attached); err != nil {
				return err
			}
			session := attached.Session
			if attached.Info.Type == "page" || attached.Info.Type == "iframe" || attached.Info.Type == "webview" {
				if err := send("Emulation.setTimezoneOverride", session, map[string]any{"timezoneId": timezone}); err != nil {
					return err
				}
				// Electron may defer Emulation replies until the renderer begins initialization.
				if language != "" {
					if err := send("Emulation.setLocaleOverride", session, map[string]any{"locale": strings.ReplaceAll(language, "-", "_")}); err != nil {
						return err
					}
				}
				if err := send("Runtime.runIfWaitingForDebugger", session, map[string]any{}); err != nil {
					return err
				}
				if err := send("Target.setAutoAttach", session, map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}); err != nil {
					return err
				}
			} else if err := send("Runtime.runIfWaitingForDebugger", session, map[string]any{}); err != nil {
				return err
			}
		}
		if message.ID == 0 {
			continue
		}
		command, ok := pending[message.ID]
		if !ok {
			continue
		}
		delete(pending, message.ID)
		if detached[command.session] {
			continue
		}
		if message.Error != nil {
			return fmt.Errorf("%s: %s", command.method, message.Error.Message)
		}
		switch command.method {
		case "Emulation.setTimezoneOverride":
			zoneJSON, _ := json.Marshal(timezone)
			expression := "Intl.DateTimeFormat().resolvedOptions().timeZone === new Intl.DateTimeFormat('en', {timeZone:" + string(zoneJSON) + "}).resolvedOptions().timeZone"
			err = send("Runtime.evaluate", command.session, map[string]any{"expression": expression, "returnByValue": true})
		case "Runtime.evaluate":
			var evaluation struct {
				Result struct {
					Value bool `json:"value"`
				} `json:"result"`
			}
			if err := json.Unmarshal(message.Result, &evaluation); err != nil {
				return err
			}
			if !evaluation.Result.Value {
				return fmt.Errorf("page timezone verification failed")
			}
			if !confirmed {
				if err := ready(); err != nil {
					return err
				}
				confirmed = true
				if err := conn.SetReadDeadline(time.Time{}); err != nil {
					return err
				}
			}
		}
		if err != nil {
			return err
		}
	}
}
