//go:build windows

package launcher

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestPackageTimezoneCommandRespectsDisabledAndRejectsConflicts(t *testing.T) {
	command := []string{"ChatGPT.exe", "--remote-debugging-port=9222"}
	got, port, err := packageTimezoneCommand(command, "")
	if err != nil || port != 0 || len(got) != len(command) {
		t.Fatal("disabled emulation changed command")
	}
	if _, _, err := packageTimezoneCommand(command, "America/Los_Angeles"); err == nil {
		t.Fatal("accepted competing debugger")
	}
	got, port, err = packageTimezoneCommand([]string{"ChatGPT.exe"}, "Asia/Hong_Kong")
	if err != nil || port <= 0 || got[1] != "--remote-debugging-address=127.0.0.1" {
		t.Fatalf("command=%q port=%d err=%v", got, port, err)
	}
}

// Emulation replies can wait for Runtime.runIfWaitingForDebugger in Electron.
// Also prove future windows receive overrides while the first window remains open.
func TestPackageTimezoneResumesBeforeWaitingForRepliesAndKeepsFutureWindows(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://unreachable.invalid:1")
	exited := make(chan struct{})
	ready := make(chan struct{})
	serverResult := make(chan error, 1)
	var server *httptest.Server
	upgrader := websocket.Upgrader{}
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": strings.Replace(server.URL, "http://", "ws://", 1) + "/browser"})
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverResult <- err
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		err = func() error {
			var message timezoneMessage
			if err := conn.ReadJSON(&message); err != nil {
				return err
			}
			if message.Method != "Target.setAutoAttach" {
				return fmt.Errorf("missing auto attach")
			}
			if err := conn.WriteJSON(map[string]any{"id": message.ID, "result": map[string]any{}}); err != nil {
				return err
			}
			for _, session := range []string{"first", "second"} {
				if err := conn.WriteJSON(map[string]any{"method": "Target.attachedToTarget", "params": map[string]any{"sessionId": session, "targetInfo": map[string]any{"type": "page"}}}); err != nil {
					return err
				}
				var commands []timezoneMessage
				foundZone, foundLocale := false, false
				for {
					if err := conn.ReadJSON(&message); err != nil {
						return err
					}
					commands = append(commands, message)
					if message.Method == "Emulation.setTimezoneOverride" {
						foundZone = strings.Contains(string(message.Params), "Asia/Hong_Kong")
					}
					if message.Method == "Emulation.setLocaleOverride" {
						foundLocale = true
					}
					if message.Method == "Runtime.runIfWaitingForDebugger" {
						break
					}
				}
				if !foundZone || !foundLocale {
					return fmt.Errorf("resumed before overrides were sent")
				}
				for _, command := range commands {
					if err := conn.WriteJSON(map[string]any{"id": command.ID, "result": map[string]any{}}); err != nil {
						return err
					}
				}
				for {
					if err := conn.ReadJSON(&message); err != nil {
						return err
					}
					if message.Method == "Runtime.evaluate" {
						if !strings.Contains(string(message.Params), "new Intl.DateTimeFormat") {
							return fmt.Errorf("missing canonical timezone verification")
						}
						if err := conn.WriteJSON(map[string]any{"id": message.ID, "result": map[string]any{"result": map[string]any{"value": true}}}); err != nil {
							return err
						}
						break
					}
					if err := conn.WriteJSON(map[string]any{"id": message.ID, "result": map[string]any{}}); err != nil {
						return err
					}
				}
				if session == "first" {
					select {
					case <-ready:
					case <-time.After(5 * time.Second):
						return fmt.Errorf("missing startup confirmation")
					}
				}
			}
			close(exited)
			return nil
		}()
		serverResult <- err
	}))
	defer server.Close()
	_, portString, _ := net.SplitHostPort(server.Listener.Addr().String())
	port, _ := strconv.Atoi(portString)
	err := maintainPackageTimezone(port, "Asia/Hong_Kong", "zh-HK", func() error { close(ready); return nil }, exited)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-serverResult; err != nil {
		t.Fatal(err)
	}
}
