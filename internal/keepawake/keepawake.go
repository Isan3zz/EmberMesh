package keepawake

import "sync"

type platformDriver interface {
	Enable() error
	Disable() error
	Close() error
}

// Manager provides thread-safe cross-platform system sleep prevention.
type Manager struct {
	mu      sync.Mutex
	enabled bool
	closed  bool
	driver  platformDriver
}

func NewManager() *Manager {
	return &Manager{
		driver: newPlatformDriver(),
	}
}

func (m *Manager) SetEnabled(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	if m.enabled == enabled {
		return nil
	}
	var err error
	if enabled {
		err = m.driver.Enable()
	} else {
		err = m.driver.Disable()
	}
	if err != nil {
		return err
	}
	m.enabled = enabled
	return nil
}

func (m *Manager) Enabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	m.enabled = false
	return m.driver.Close()
}
