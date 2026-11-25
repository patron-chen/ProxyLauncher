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
	values := response.Values
	if response.Error != "" || values == nil || values.Proxy != "http://127.0.0.1:8080" ||
		values.Timezone != "" || values.Language != "" {
		t.Fatalf("response %s does not preserve explicitly disabled values", &output)
	}
}

func TestGUIValidationPreservesStrictChildInjection(t *testing.T) {
	for _, test := range []struct {
		name  string
		value *bool
		want  bool
	}{
		{name: "omitted", want: true},
		{name: "disabled", value: new(bool)},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := guiRequest{Operation: "validate", Values: guiValues{StrictChildInjection: test.value}}
			var response guiResponse
			if err := handleGUIRequest(request, &response); err != nil {
				t.Fatal(err)
			}
			if got := response.Values.StrictChildInjection; got == nil || *got != test.want {
				t.Fatalf("strictChildInjection did not preserve %s", test.name)
			}
		})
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
