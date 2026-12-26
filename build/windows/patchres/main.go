// Command patchres embeds the Windows application icon and VS_VERSIONINFO metadata
// directly into a linked 64-bit Windows .exe using Viva's pure-Go winres PE patcher.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/vivaui/viva/tools/winres"
)

func patchExe(exePath, icoPath string) error {
	exeBytes, err := os.ReadFile(exePath)
	if err != nil {
		return fmt.Errorf("read exe %q: %w", exePath, err)
	}
	icoBytes, err := os.ReadFile(icoPath)
	if err != nil {
		return fmt.Errorf("read icon %q: %w", icoPath, err)
	}
	if len(icoBytes) == 0 {
		return fmt.Errorf("icon %q is empty", icoPath)
	}

	patched, err := winres.Patch(exeBytes, icoBytes, winres.Info{
		Name:        "EmberMesh",
		Description: "EmberMesh - Zero-Server P2P AI Quota Mesh",
		Version:     "0.1.0",
		Publisher:   "EmberMesh",
		Copyright:   "Copyright (c) 2026 EmberMesh Contributors",
		File:        filepath.Base(exePath),
	})
	if err != nil {
		if errors.Is(err, winres.ErrHasResources) {
			return nil
		}
		return fmt.Errorf("patch failed: %w", err)
	}
	if err := os.WriteFile(exePath, patched, 0o755); err != nil {
		return fmt.Errorf("write exe %q: %w", exePath, err)
	}
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./build/windows/patchres <path/to/embermesh.exe> [path/to/icon.ico]")
		os.Exit(2)
	}
	exePath := os.Args[1]
	icoPath := filepath.Join("build", "windows", "icon.ico")
	if len(os.Args) >= 3 {
		icoPath = os.Args[2]
	}

	if err := patchExe(exePath, icoPath); err != nil {
		fmt.Fprintf(os.Stderr, "patchres: %v\n", err)
		os.Exit(1)
	}
}
