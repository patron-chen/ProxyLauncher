//go:build windows

package launcher

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A second debugger connection observes the helper's override on a newly created window.
func verifyFuturePackageWindow(t *testing.T, port int, timezone, language string) {
	t.Helper()
	host := "127.0.0.1:" + strconv.Itoa(port)
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + host + "/json/version")
	if err != nil {
		t.Fatal(err)
	}
	var metadata struct {
		URL string `json:"webSocketDebuggerUrl"`
	}
	err = json.NewDecoder(response.Body).Decode(&metadata)
	response.Body.Close()
	if err != nil || !strings.HasPrefix(metadata.URL, "ws://"+host+"/") {
		t.Fatalf("invalid isolated debugger metadata: %v", err)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second, Proxy: nil}
	connection, _, err := dialer.Dial(metadata.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	sequence := 0
	call := func(method, session string, params any) json.RawMessage {
		t.Helper()
		sequence++
		_ = connection.SetWriteDeadline(time.Now().Add(3 * time.Second))
		_ = connection.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err := connection.WriteJSON(map[string]any{"id": sequence, "method": method, "sessionId": session, "params": params}); err != nil {
			t.Fatal(err)
		}
		for {
			var message timezoneMessage
			if err := connection.ReadJSON(&message); err != nil {
				t.Fatal(err)
			}
			if message.ID != sequence {
				continue
			}
			if message.Error != nil {
				t.Fatalf("%s: %s", method, message.Error.Message)
			}
			return message.Result
		}
	}
	var target struct{ TargetID string }
	if err := json.Unmarshal(call("Target.createTarget", "", map[string]any{"url": "about:blank", "newWindow": true}), &target); err != nil || target.TargetID == "" {
		t.Fatalf("create future window: %v", err)
	}
	defer call("Target.closeTarget", "", map[string]any{"targetId": target.TargetID})
	var attached struct{ SessionID string }
	if err := json.Unmarshal(call("Target.attachToTarget", "", map[string]any{"targetId": target.TargetID, "flatten": true}), &attached); err != nil || attached.SessionID == "" {
		t.Fatalf("attach future window: %v", err)
	}
	zone, _ := json.Marshal(timezone)
	locale, _ := json.Marshal(language)
	expression := "Intl.DateTimeFormat().resolvedOptions().timeZone === new Intl.DateTimeFormat('en', {timeZone:" + string(zone) + "}).resolvedOptions().timeZone && Intl.DateTimeFormat().resolvedOptions().locale === " + string(locale)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var evaluation struct {
			Result struct{ Value bool }
		}
		if err := json.Unmarshal(call("Runtime.evaluate", attached.SessionID, map[string]any{"expression": expression, "returnByValue": true}), &evaluation); err != nil {
			t.Fatal(err)
		}
		if evaluation.Result.Value {
			t.Log("future window timezone and locale verified")
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("future window did not inherit the helper's timezone and locale override")
}
