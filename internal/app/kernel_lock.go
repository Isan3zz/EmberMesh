package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/gofrs/flock"

	"embermesh/internal/fssec"
)

const (
	KernelLockFilename  = "kernel.lock"
	RuntimeInfoFilename = "runtime.json"
)

// ErrKernelLocked indicates another EmberMesh process currently holds kernel.lock
// (protecting tsnet state and embedded cpa-config.yaml).
var ErrKernelLocked = errors.New("embermesh kernel lock is held by another process")

// RuntimeInfo is written atomically by the kernel host process to <AppDataDir>/runtime.json
// so companion processes (e.g. EmberMesh Studio) can discover and authenticate against the local control plane.
type RuntimeInfo struct {
	PID           int    `json:"pid"`
	Role          string `json:"role"` // "node" | "studio"
	Version       string `json:"version"`
	GatewayAddr   string `json:"gateway_addr"`
	ControlToken  string `json:"control_token"`
	StartedAtUnix int64  `json:"started_at_unix"`
}

// KernelLock wraps a non-blocking cross-platform OS file lock (gofrs/flock) on <AppDataDir>/kernel.lock.
type KernelLock struct {
	mu   sync.Mutex
	path string
	fl   *flock.Flock
}

func NewKernelLock(dataDir string) *KernelLock {
	return &KernelLock{
		path: filepath.Join(dataDir, KernelLockFilename),
	}
}

func (k *KernelLock) Path() string {
	return k.path
}

// TryAcquire attempts a non-blocking exclusive lock on kernel.lock.
// Returns (true, nil) if acquired, (false, nil) if another process holds the lock.
func (k *KernelLock) TryAcquire() (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.fl != nil && k.fl.Locked() {
		return true, nil
	}
	dir := filepath.Dir(k.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("create kernel lock dir: %w", err)
	}
	_ = fssec.RestrictDirToCurrentUser(dir)

	fl := flock.New(k.path)
	locked, err := fl.TryLock()
	if err != nil {
		_ = fl.Close()
		return false, fmt.Errorf("try lock %s: %w", k.path, err)
	}
	if !locked {
		_ = fl.Close()
		return false, nil
	}
	k.fl = fl
	return true, nil
}

func (k *KernelLock) Locked() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.fl != nil && k.fl.Locked()
}

func (k *KernelLock) Release() error {
	k.mu.Lock()
	fl := k.fl
	k.fl = nil
	k.mu.Unlock()
	if fl == nil {
		return nil
	}
	errUnlock := fl.Unlock()
	errClose := fl.Close()
	if errUnlock != nil {
		return errUnlock
	}
	return errClose
}

// GenerateControlToken returns a 32-byte cryptographically random hex token (64 hex chars).
func GenerateControlToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate control token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// WriteRuntimeInfo atomically writes runtime.json protected by current-user OS ACLs (0600 on Unix,
// protected TOKEN_USER DACL on Windows).
func WriteRuntimeInfo(dataDir string, info RuntimeInfo) error {
	if strings.TrimSpace(dataDir) == "" {
		return errors.New("dataDir is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	if err := fssec.RestrictDirToCurrentUser(dataDir); err != nil {
		return fmt.Errorf("restrict data dir permissions: %w", err)
	}

	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal runtime info: %w", err)
	}

	targetPath := filepath.Join(dataDir, RuntimeInfoFilename)
	tmpFile, err := os.CreateTemp(dataDir, "runtime-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp runtime file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp runtime file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp runtime file: %w", err)
	}
	if err := fssec.RestrictFileToCurrentUser(tmpPath); err != nil {
		return fmt.Errorf("restrict temp runtime file permissions: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rename runtime info: %w", err)
	}
	cleanupTmp = false
	if err := fssec.RestrictFileToCurrentUser(targetPath); err != nil {
		return fmt.Errorf("restrict runtime info permissions: %w", err)
	}
	return nil
}

// ReadRuntimeInfo reads and decodes <dataDir>/runtime.json.
func ReadRuntimeInfo(dataDir string) (*RuntimeInfo, error) {
	path := filepath.Join(dataDir, RuntimeInfoFilename)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var info RuntimeInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, fmt.Errorf("parse runtime info: %w", err)
	}
	return &info, nil
}

// CleanupRuntimeInfo removes <dataDir>/runtime.json ONLY when its stored PID matches expectedPID,
// preventing a shutting-down process from clobbering a newly started kernel host's metadata.
func CleanupRuntimeInfo(dataDir string, expectedPID int) error {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	info, err := ReadRuntimeInfo(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if expectedPID > 0 && info.PID != expectedPID {
		return nil
	}
	path := filepath.Join(dataDir, RuntimeInfoFilename)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *AppService) acquireKernelLock() error {
	if s.configDir == "" {
		return nil
	}
	s.mu.Lock()
	lock := s.kernelLock
	if lock == nil {
		lock = NewKernelLock(s.configDir)
	}
	s.mu.Unlock()
	if lock.Locked() {
		return nil
	}
	acquired, err := lock.TryAcquire()
	if err != nil {
		return fmt.Errorf("acquire kernel lock: %w", err)
	}
	if !acquired {
		return ErrKernelLocked
	}
	s.mu.Lock()
	s.kernelLock = lock
	s.mu.Unlock()
	return nil
}

func (s *AppService) releaseKernelLock() {
	s.mu.Lock()
	lock := s.kernelLock
	s.kernelLock = nil
	s.mu.Unlock()
	if lock != nil {
		_ = lock.Release()
	}
}

// SetKernelRole records the host role written into runtime.json ("node" or "studio").
func (s *AppService) SetKernelRole(role string) {
	s.mu.Lock()
	if trimmed := strings.TrimSpace(role); trimmed != "" {
		s.kernelRole = trimmed
	}
	s.mu.Unlock()
}

// AttachKernelLock binds an already-acquired KernelLock onto AppService before Start().
func (s *AppService) AttachKernelLock(lock *KernelLock, role string) {
	s.mu.Lock()
	s.kernelLock = lock
	if trimmed := strings.TrimSpace(role); trimmed != "" {
		s.kernelRole = trimmed
	}
	s.mu.Unlock()
}

// ControlToken returns the active loopback control plane bearer token.
func (s *AppService) ControlToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.controlToken
}

func (s *AppService) writeRuntimeInfo(role, controlToken string, startedAt int64) {
	if s.configDir == "" || s.localGW == nil {
		return
	}
	if err := WriteRuntimeInfo(s.configDir, RuntimeInfo{
		PID:           os.Getpid(),
		Role:          role,
		Version:       AppVersion,
		GatewayAddr:   s.localGW.Addr(),
		ControlToken:  controlToken,
		StartedAtUnix: startedAt,
	}); err != nil {
		log.Printf("embermesh: write runtime.json warning: %v", err)
	}
}
