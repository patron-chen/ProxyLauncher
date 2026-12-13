package main

import (
	"archive/zip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var releaseFiles = [...]string{
	"ProxyLauncherGui.exe",
	"ProxyLauncherGui.dll",
	"ProxyLauncherGui.deps.json",
	"ProxyLauncherGui.runtimeconfig.json",
	"Microsoft.Windows.SDK.NET.dll",
	"WinRT.Runtime.dll",
	"engine/ProxyLaunchEngine.exe",
	"engine/proxy-hook-x64.dll",
	"engine/proxy-hook-x86.dll",
	"engine/proxy-injector-x64.exe",
	"engine/proxy-injector-x86.exe",
	"README.md",
	"CHANGELOG.md",
	"THIRD_PARTY_NOTICES.md",
	"licenses/Detours.txt",
	"licenses/Gorilla-WebSocket.txt",
	"licenses/Unicode.txt",
}

func packageRelease(payload, output string) error {
	directory := filepath.Dir(output)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	// Create candidates next to their destinations for replacement after validation.
	candidate, err := os.CreateTemp(directory, ".package-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(candidate.Name())
	hashes, err := writeArchive(candidate, payload)
	if err := errors.Join(err, candidate.Close()); err != nil {
		return err
	}
	if err := verifyArchive(candidate.Name(), hashes); err != nil {
		return err
	}

	archiveFile, err := os.Open(candidate.Name())
	if err != nil {
		return err
	}
	digest, err := fileHash(archiveFile)
	if err := errors.Join(err, archiveFile.Close()); err != nil {
		return err
	}
	checksum, err := os.CreateTemp(directory, ".package-*.sha256")
	if err != nil {
		return err
	}
	defer os.Remove(checksum.Name())
	_, err = fmt.Fprintf(checksum, "%X  %s\r\n", digest, filepath.Base(output))
	if err := errors.Join(err, checksum.Close()); err != nil {
		return err
	}

	if err := os.Rename(candidate.Name(), output); err != nil {
		return err
	}
	if err := os.Rename(checksum.Name(), output+".sha256"); err != nil {
		return err
	}
	fmt.Printf("Package: %s\nSHA-256: %s.sha256\nVerified %d ZIP entries.\n", output, output, len(releaseFiles))
	return nil
}

func writeArchive(destination io.Writer, payload string) (map[string][sha256.Size]byte, error) {
	archive := zip.NewWriter(destination)
	hashes := make(map[string][sha256.Size]byte, len(releaseFiles))
	for _, name := range releaseFiles {
		entry := "ProxyLauncherGui/" + name
		digest, err := writeArchiveFile(archive, entry, filepath.Join(payload, filepath.FromSlash(name)))
		if err != nil {
			archive.Close()
			return nil, fmt.Errorf("add ZIP entry %s: %w", name, err)
		}
		hashes[entry] = digest
	}
	return hashes, archive.Close()
}

func writeArchiveFile(archive *zip.Writer, name, path string) ([sha256.Size]byte, error) {
	source, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	header.Name = name
	header.Method = zip.Deflate
	entry, err := archive.CreateHeader(header)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(entry, hash), source)
	return [sha256.Size]byte(hash.Sum(nil)), err
}

func verifyArchive(path string, hashes map[string][sha256.Size]byte) error {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	if len(archive.File) != len(hashes) {
		return fmt.Errorf("unexpected number of ZIP entries")
	}
	for _, entry := range archive.File {
		expected, ok := hashes[entry.Name]
		if !ok {
			return fmt.Errorf("unexpected ZIP entry %q", entry.Name)
		}
		reader, err := entry.Open()
		if err != nil {
			return err
		}
		actual, err := fileHash(reader)
		if err := errors.Join(err, reader.Close()); err != nil {
			return err
		}
		if actual != expected {
			return fmt.Errorf("ZIP content hash mismatch: %s", entry.Name)
		}
		delete(hashes, entry.Name)
	}
	return nil
}

func fileHash(input io.Reader) ([sha256.Size]byte, error) {
	hash := sha256.New()
	_, err := io.Copy(hash, input)
	return [sha256.Size]byte(hash.Sum(nil)), err
}
