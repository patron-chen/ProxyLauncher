//go:build windows

package launcher

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestUnsupportedTargetArchitectureErrorClassifiesNonAMD64Targets(t *testing.T) {
	cases := []struct {
		name           string
		processMachine uint16
		nativeMachine  uint16
		message        string
	}{
		{name: "x86 on amd64", processMachine: 0x014c, nativeMachine: imageFileMachineAMD64, message: "processMachine=0x014c nativeMachine=0x8664"},
		{name: "arm64 on arm64", processMachine: 0xaa64, nativeMachine: 0xaa64, message: "processMachine=0xaa64 nativeMachine=0xaa64"},
		{name: "unknown native machine", processMachine: imageFileMachineUnknown, nativeMachine: 0xffff, message: "processMachine=0x0000 nativeMachine=0xffff"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := classifyTargetArchitecture(testCase.processMachine, testCase.nativeMachine)
			if err == nil {
				t.Fatal("expected unsupported architecture")
			}
			wrapped := fmt.Errorf("architecture check: %w", err)
			var classified *unsupportedTargetArchitectureError
			if !strings.Contains(wrapped.Error(), testCase.message) {
				t.Fatalf("error = %q, want %q", wrapped, testCase.message)
			}
			if !errors.As(wrapped, &classified) || classified.processMachine != testCase.processMachine || classified.nativeMachine != testCase.nativeMachine {
				t.Fatalf("errors.As did not preserve architecture classification")
			}
		})
	}

	if err := classifyTargetArchitecture(imageFileMachineUnknown, imageFileMachineAMD64); err != nil {
		t.Fatalf("native amd64 target classified as unsupported: %v", err)
	}
}
