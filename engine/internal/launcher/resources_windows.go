//go:build windows

package launcher

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"
)

const (
	spoofDLLResourceID   = 201
	resourceTypeRCDATA   = 10
	maxEmbeddedDLLLength = 16 * 1024 * 1024
)

var (
	procGetModuleHandle = kernel32.NewProc("GetModuleHandleW")
	procFindResource    = kernel32.NewProc("FindResourceW")
	procSizeofResource  = kernel32.NewProc("SizeofResource")
	procLoadResource    = kernel32.NewProc("LoadResource")
	procLockResource    = kernel32.NewProc("LockResource")
	procRtlMoveMemory   = kernel32.NewProc("RtlMoveMemory")
)

func extractEmbeddedSpoofDLL() (string, error) {
	module, _, moduleErr := procGetModuleHandle.Call(0)
	if module == 0 {
		return "", moduleErr
	}
	resource, _, findErr := procFindResource.Call(module, spoofDLLResourceID, resourceTypeRCDATA)
	if resource == 0 {
		return "", fmt.Errorf("RCDATA resource %d: %w", spoofDLLResourceID, findErr)
	}
	size, _, sizeErr := procSizeofResource.Call(module, resource)
	if size == 0 || size > maxEmbeddedDLLLength {
		return "", fmt.Errorf("invalid embedded DLL size %d: %w", size, sizeErr)
	}
	handle, _, loadErr := procLoadResource.Call(module, resource)
	if handle == 0 {
		return "", loadErr
	}
	pointer, _, lockErr := procLockResource.Call(handle)
	if pointer == 0 {
		return "", lockErr
	}
	data := make([]byte, int(size))
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&data[0])), pointer, size)
	hash := sha256.Sum256(data)
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	directory := filepath.Join(cache, "CodexProxyLauncher")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(directory, fmt.Sprintf("locale-spoof-x64-%x.dll", hash[:8]))
	if existing, err := os.ReadFile(path); err == nil {
		if sha256.Sum256(existing) == hash {
			return path, nil
		}
		return "", fmt.Errorf("cached DLL hash mismatch: %s", path)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	temporary, err := os.CreateTemp(directory, "locale-spoof-*.tmp")
	if err != nil {
		return "", err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return "", err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return "", err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return "", err
	}
	if err := temporary.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		if existing, readErr := os.ReadFile(path); readErr == nil && sha256.Sum256(existing) == hash {
			return path, nil
		}
		return "", err
	}
	return path, nil
}
