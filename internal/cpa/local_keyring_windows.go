//go:build windows

package cpa

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winCredTypeGeneric = 1
	winErrNotFound     = syscall.Errno(1168)
)

var (
	advapi32DLL   = windows.NewLazySystemDLL("advapi32.dll")
	procCredReadW = advapi32DLL.NewProc("CredReadW")
	procCredFree  = advapi32DLL.NewProc("CredFree")
)

type winCredential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// readOSKeyringSecret reads a generic credential stored using go-keyring's Windows
// target layout ("<service>:<account>") via advapi32.dll CredReadW without spawning a subprocess.
func readOSKeyringSecret(_ context.Context, service, account string) ([]byte, error) {
	target := service + ":" + account
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil, err
	}

	var cred *winCredential
	r1, _, lastErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		uintptr(winCredTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&cred)),
	)
	if r1 == 0 {
		if errors.Is(lastErr, winErrNotFound) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("wincred read %s: %w", target, lastErr)
	}
	defer func() {
		_, _, _ = procCredFree.Call(uintptr(unsafe.Pointer(cred)))
	}()

	if cred == nil || cred.CredentialBlobSize == 0 || cred.CredentialBlob == nil {
		return nil, os.ErrNotExist
	}
	blob := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	out := make([]byte, len(blob))
	copy(out, blob)
	return out, nil
}

// readClaudeOSKeyringJSON returns os.ErrNotExist on Windows because Claude Code stores
// its local OAuth credentials in ~/.claude/.credentials.json.
func readClaudeOSKeyringJSON(_ context.Context) ([]byte, error) {
	return nil, os.ErrNotExist
}
