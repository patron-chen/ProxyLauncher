package launcher

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestGUIValidationPreservesExplicitOffAndNormalizesProxy(t *testing.T) {
	input := strings.NewReader(`{"operation":"validate","values":{"proxy":"127.0.0.1:8080","timezone":"","language":""}}`)
	var output bytes.Buffer
	if err := RunGUI(input, &output); err != nil {
		t.Fatal(err)
	}
	var response guiResponse
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	want := guiValues{Proxy: "http://127.0.0.1:8080"}
	if response.Error != "" || response.Values == nil || *response.Values != want {
		t.Fatalf("response %s does not preserve explicitly disabled values", &output)
	}
}

func TestGUIValidationOnlyAppliesChromiumArgumentsWhenRequested(t *testing.T) {
	request := guiRequest{
		Operation: "validate",
		Values:    guiValues{Language: "en-US"},
		Arguments: []string{"--lang=zh-HK"},
	}
	if err := handleGUIRequest(request, &guiResponse{}); err != nil {
		t.Fatal(err)
	}
	request.Chromium = true
	if err := handleGUIRequest(request, &guiResponse{}); err == nil {
		t.Fatal("expected Chromium language conflict")
	}
}
