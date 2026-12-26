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

	exeBytes, err := os.ReadFile(exePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "patchres: read exe: %v\n", err)
		os.Exit(1)
	}
	var icoBytes []byte
	if data, err := os.ReadFile(icoPath); err == nil {
		icoBytes = data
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
			return
		}
		fmt.Fprintf(os.Stderr, "patchres: patch failed: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(exePath, patched, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "patchres: write exe: %v\n", err)
		os.Exit(1)
	}
}
