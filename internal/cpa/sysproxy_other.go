//go:build !windows

package cpa

func detectPlatformSystemProxy() string {
	return ""
}
