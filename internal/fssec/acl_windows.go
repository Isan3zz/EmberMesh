//go:build windows

package fssec

import (
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

// RestrictDirToCurrentUser applies a protected NTFS DACL granting GENERIC_ALL strictly
// to the current process's logged-in user SID (blocking inherited ACLs).
func RestrictDirToCurrentUser(dir string) error {
	return setCurrentUserProtectedDACL(dir, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
}

// RestrictFileToCurrentUser applies a protected NTFS DACL granting GENERIC_ALL strictly
// to the current process's logged-in user SID (blocking inherited ACLs).
func RestrictFileToCurrentUser(path string) error {
	return setCurrentUserProtectedDACL(path, windows.NO_INHERITANCE)
}

func setCurrentUserProtectedDACL(path string, inheritance uint32) error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("open process token: %w", err)
	}
	defer func() { _ = token.Close() }()

	tokenUser, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("get token user: %w", err)
	}
	sid := tokenUser.User.Sid
	if sid == nil {
		return fmt.Errorf("current process token user sid is nil")
	}

	var pinner runtime.Pinner
	pinner.Pin(sid)
	defer pinner.Unpin()

	entries := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		},
	}

	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return fmt.Errorf("build current-user acl: %w", err)
	}

	secInfo := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, secInfo, nil, nil, acl, nil); err != nil {
		return fmt.Errorf("set protected dacl on %s: %w", path, err)
	}
	return nil
}
