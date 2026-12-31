package store

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"embermesh/internal/fssec"
)

const (
	currentIndexVersion = 1
	currentPrefsVersion = 1
	maxEventLineBytes   = 16 << 20 // 16 MiB max JSONL event line size
)

// WorkspaceMode specifies whether a thread runs in an isolated Git worktree or directly in the repo root.
type WorkspaceMode string

const (
	WorkspaceModeWorktree WorkspaceMode = "worktree"
	WorkspaceModeDirect   WorkspaceMode = "direct"
)

// Project represents an imported or newly created local codebase registered in EmberMesh Studio.
type Project struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Path            string   `json:"path"`
	IsGitRepo       bool     `json:"is_git_repo"`
	DefaultBranch   string   `json:"default_branch,omitempty"`
	HasCommits      bool     `json:"has_commits"`
	EnvCopyPatterns []string `json:"env_copy_patterns,omitempty"`
	CreatedAtUnix   int64    `json:"created_at_unix"`
}

// ThreadMeta stores persistent metadata for one Agent conversation thread.
type ThreadMeta struct {
	ID              string        `json:"id"`
	SessionID       string        `json:"session_id"`
	SessionToken    string        `json:"session_token"`
	ProjectID       string        `json:"project_id"`
	AgentKind       string        `json:"agent_kind"` // "claude" | "codex" | "antigravity" | "acp:<id>"
	Title           string        `json:"title"`
	TitleSource     string        `json:"title_source,omitempty"` // "" | "placeholder" | "auto" | "manual"
	BaseBranch      string        `json:"base_branch,omitempty"`
	WorkBranch      string        `json:"work_branch,omitempty"`
	WorkDir         string        `json:"work_dir,omitempty"`
	WorkspaceMode   WorkspaceMode `json:"workspace_mode"`
	NativeSessionID string        `json:"native_session_id,omitempty"`
	Model           string        `json:"model,omitempty"`
	Effort          string        `json:"effort,omitempty"`          // "low" | "medium" | "high" | "xhigh" | "max"
	PermissionMode  string        `json:"permission_mode,omitempty"` // "ask" | "accept_edits" | "auto"
	RouteScope      string        `json:"route_scope,omitempty"`     // "inherit" | "manual" | "failover" | "smart_burn"
	TargetNodeID    string        `json:"target_node_id,omitempty"`
	CreatedAtUnix   int64         `json:"created_at_unix"`
	UpdatedAtUnix   int64         `json:"updated_at_unix"`
	Pinned          bool          `json:"pinned,omitempty"`
	Archived        bool          `json:"archived,omitempty"`
}

// CustomAgentConfig configures a user-registered ACP-compatible Agent CLI shown in the left Agent rail.
type CustomAgentConfig struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Command       string            `json:"command"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	DefaultModel  string            `json:"default_model,omitempty"`
	ProviderHint  string            `json:"provider_hint,omitempty"` // "claude" | "codex" | "gemini"
	CreatedAtUnix int64             `json:"created_at_unix"`
}

// PendingCleanupEntry tracks a deleted thread's worktree directory that could not be removed immediately
// (e.g. held open by an external editor or language server on Windows) for background retry.
type PendingCleanupEntry struct {
	RepoRoot     string `json:"repo_root"`
	WorktreeDir  string `json:"worktree_dir"`
	WorkBranch   string `json:"work_branch,omitempty"`
	AddedAtUnix  int64  `json:"added_at_unix"`
	LastErrorMsg string `json:"last_error_msg,omitempty"`
}

// StudioPreferences stores purely local workbench layout & default preferences.
type StudioPreferences struct {
	PreferredShell       string            `json:"preferred_shell,omitempty"` // "studio" | "dashboard"
	ActiveAgentKind      string            `json:"active_agent_kind,omitempty"`
	ActiveThreadID       string            `json:"active_thread_id,omitempty"`
	SidebarWidth         float32           `json:"sidebar_width,omitempty"`
	DiffWidth            float32           `json:"diff_width,omitempty"`
	TerminalHeight       float32           `json:"terminal_height,omitempty"`
	DiffOpen             bool              `json:"diff_open"`
	TerminalOpen         bool              `json:"terminal_open"`
	RightPanelTab        string            `json:"right_panel_tab,omitempty"`
	DefaultWorktreeRoot  string            `json:"default_worktree_root,omitempty"`
	AgentRailInitialized bool              `json:"agent_rail_initialized,omitempty"`
	EnabledAgentKinds    []string          `json:"enabled_agent_kinds,omitempty"`
	AgentAccentColors    map[string]string `json:"agent_accent_colors,omitempty"` // agentKind -> "#RRGGBB"
}

// Index is persisted atomically at <AppDataDir>/studio/index.json.
// Layout preferences live in prefs.json; Preferences is kept only for transparent
// migration from pre-split index.json files and is omitted on all new saves.
type Index struct {
	Version        int                   `json:"version"`
	Projects       []Project             `json:"projects"`
	Threads        []ThreadMeta          `json:"threads"`
	CustomAgents   []CustomAgentConfig   `json:"custom_agents,omitempty"`
	PendingCleanup []PendingCleanupEntry `json:"pending_cleanup,omitempty"`
	Preferences    *StudioPreferences    `json:"preferences,omitempty"`
}

// prefsFile is persisted atomically at <AppDataDir>/studio/prefs.json.
type prefsFile struct {
	Version     int               `json:"version"`
	Preferences StudioPreferences `json:"preferences"`
}

// StoredEvent is one compact block-level record persisted in threads/<threadID>.jsonl.
type StoredEvent struct {
	Seq       uint64          `json:"seq"`
	Type      string          `json:"type"`
	TurnID    string          `json:"turn_id,omitempty"`
	Timestamp int64           `json:"ts"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// Store provides zero-CGO pure-local JSON/JSONL persistence under <AppDataDir>/studio/.
type Store struct {
	mu               sync.RWMutex
	rootDir          string
	indexPath        string
	prefsPath        string
	threadsDir       string
	runtimeDir       string
	index            Index
	prefs            StudioPreferences
	indexLoaded      bool
	threadsByID      map[string]int
	threadsBySession map[string]int
	threadsByWorkDir map[string]int
}

func defaultStudioPreferences() StudioPreferences {
	return StudioPreferences{
		ActiveAgentKind: "claude",
		SidebarWidth:    264,
		DiffWidth:       380,
		TerminalHeight:  210,
		DiffOpen:        true,
		TerminalOpen:    false,
	}
}

func normalizeStudioPreferences(p StudioPreferences) StudioPreferences {
	if p.ActiveAgentKind == "" {
		p.ActiveAgentKind = "claude"
	}
	if p.SidebarWidth <= 0 {
		p.SidebarWidth = 264
	}
	if p.DiffWidth <= 0 {
		p.DiffWidth = 380
	}
	if p.TerminalHeight <= 0 {
		p.TerminalHeight = 210
	}
	return p
}

func cloneStudioPreferences(p StudioPreferences) StudioPreferences {
	if len(p.EnabledAgentKinds) > 0 {
		p.EnabledAgentKinds = append([]string(nil), p.EnabledAgentKinds...)
	}
	if len(p.AgentAccentColors) > 0 {
		cp := make(map[string]string, len(p.AgentAccentColors))
		for k, v := range p.AgentAccentColors {
			cp[k] = v
		}
		p.AgentAccentColors = cp
	}
	return p
}

// Open initializes the local studio directory, cleans stale crash-leftover runtime token files,
// and loads index.json and prefs.json (transparently migrating legacy index preferences).
func Open(appDataDir string) (*Store, error) {
	if strings.TrimSpace(appDataDir) == "" {
		return nil, errors.New("appDataDir is required")
	}
	root := filepath.Join(appDataDir, "studio")
	threadsDir := filepath.Join(root, "threads")
	runtimeDir := filepath.Join(root, "runtime")

	for _, d := range []string{root, threadsDir, runtimeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("create studio dir %s: %w", d, err)
		}
		_ = fssec.RestrictDirToCurrentUser(d)
	}

	s := &Store{
		rootDir:    root,
		indexPath:  filepath.Join(root, "index.json"),
		prefsPath:  filepath.Join(root, "prefs.json"),
		threadsDir: threadsDir,
		runtimeDir: runtimeDir,
		index: Index{
			Version:  currentIndexVersion,
			Projects: []Project{},
			Threads:  []ThreadMeta{},
		},
		prefs:            defaultStudioPreferences(),
		threadsByID:      make(map[string]int),
		threadsBySession: make(map[string]int),
		threadsByWorkDir: make(map[string]int),
	}

	// Sweep any stale per-session runtime token files left from a prior abnormal exit.
	_ = s.CleanupRuntimeDir()

	legacyPrefs, err := s.loadIndex()
	if err != nil {
		return nil, err
	}
	if err := s.loadPrefs(legacyPrefs); err != nil {
		return nil, err
	}
	s.indexLoaded = true
	// Sweep orphaned agy-sessions directories that no longer correspond to any persisted thread.
	_ = s.CleanupStaleSessions(nil)
	return s, nil
}

func (s *Store) RootDir() string        { return s.rootDir }
func (s *Store) RuntimeDir() string     { return s.runtimeDir }
func (s *Store) AttachmentsDir() string { return filepath.Join(s.rootDir, "attachments") }

// CleanupRuntimeDir removes all files/subdirectories inside <AppDataDir>/studio/runtime/
// and sweeps orphaned agy-sessions directories once the index is loaded.
func (s *Store) CleanupRuntimeDir() error {
	entries, err := os.ReadDir(s.runtimeDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		for _, entry := range entries {
			_ = os.RemoveAll(filepath.Join(s.runtimeDir, entry.Name()))
		}
	}
	if s.indexLoaded {
		_ = s.CleanupStaleSessions(nil)
	}
	return nil
}

// CleanupStaleSessions removes any subdirectories under <AppDataDir>/studio/agy-sessions/
// whose name is not present in activeSessionIDs. When activeSessionIDs is nil, the active
// set is derived from all persisted threads currently in the store index.
func (s *Store) CleanupStaleSessions(activeSessionIDs map[string]struct{}) error {
	agyDir := filepath.Join(s.rootDir, "agy-sessions")
	entries, err := os.ReadDir(agyDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	active := activeSessionIDs
	if active == nil {
		s.mu.RLock()
		active = make(map[string]struct{}, len(s.index.Threads)*2)
		for _, th := range s.index.Threads {
			if sid := strings.TrimSpace(th.SessionID); sid != "" {
				active[sid] = struct{}{}
				active[sanitizeFilename(sid)] = struct{}{}
			}
		}
		s.mu.RUnlock()
	}
	for _, entry := range entries {
		name := entry.Name()
		if _, keep := active[name]; keep {
			continue
		}
		_ = os.RemoveAll(filepath.Join(agyDir, name))
	}
	return nil
}

func (s *Store) loadIndex() (*StudioPreferences, error) {
	raw, err := os.ReadFile(s.indexPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.rebuildThreadIndexesLocked()
			return nil, nil
		}
		return nil, fmt.Errorf("read studio index: %w", err)
	}
	var idx Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse studio index: %w", err)
	}
	if idx.Version > currentIndexVersion {
		return nil, fmt.Errorf("unsupported studio index version %d (max supported %d)", idx.Version, currentIndexVersion)
	}
	if idx.Version <= 0 {
		idx.Version = currentIndexVersion
	}
	if idx.Projects == nil {
		idx.Projects = []Project{}
	}
	if idx.Threads == nil {
		idx.Threads = []ThreadMeta{}
	}
	legacyPrefs := idx.Preferences
	idx.Preferences = nil
	s.index = idx
	s.rebuildThreadIndexesLocked()
	return legacyPrefs, nil
}

func (s *Store) loadPrefs(legacyPrefs *StudioPreferences) error {
	raw, err := os.ReadFile(s.prefsPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read studio prefs: %w", err)
		}
		if legacyPrefs != nil {
			s.prefs = normalizeStudioPreferences(*legacyPrefs)
			if saveErr := s.savePrefsLocked(); saveErr != nil {
				return fmt.Errorf("migrate legacy studio prefs: %w", saveErr)
			}
		}
		return nil
	}
	var pf prefsFile
	if err := json.Unmarshal(raw, &pf); err != nil {
		return fmt.Errorf("parse studio prefs: %w", err)
	}
	if pf.Version > currentPrefsVersion {
		return fmt.Errorf("unsupported studio prefs version %d (max supported %d)", pf.Version, currentPrefsVersion)
	}
	s.prefs = normalizeStudioPreferences(pf.Preferences)
	return nil
}

func (s *Store) rebuildThreadIndexesLocked() {
	n := len(s.index.Threads)
	s.threadsByID = make(map[string]int, n)
	s.threadsBySession = make(map[string]int, n)
	s.threadsByWorkDir = make(map[string]int, n)
	for i, th := range s.index.Threads {
		if th.ID != "" {
			s.threadsByID[th.ID] = i
		}
		if sid := strings.TrimSpace(th.SessionID); sid != "" {
			s.threadsBySession[sid] = i
		}
		if wd := strings.TrimSpace(th.WorkDir); wd != "" {
			cleanWD := filepath.Clean(wd)
			if prevIdx, exists := s.threadsByWorkDir[cleanWD]; !exists {
				s.threadsByWorkDir[cleanWD] = i
			} else {
				prev := s.index.Threads[prevIdx]
				// Prefer non-archived, then more recently updated thread for a shared workDir.
				if (prev.Archived && !th.Archived) || (prev.Archived == th.Archived && th.UpdatedAtUnix >= prev.UpdatedAtUnix) {
					s.threadsByWorkDir[cleanWD] = i
				}
			}
		}
	}
}

func writePrivateFileAtomic(dir, pattern, targetPath string, raw []byte) error {
	tmp, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	_ = fssec.RestrictFileToCurrentUser(tmpPath)
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	_ = fssec.RestrictFileToCurrentUser(targetPath)
	return nil
}

func (s *Store) saveIndexLocked() error {
	s.index.Preferences = nil
	raw, err := json.MarshalIndent(s.index, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal studio index: %w", err)
	}
	if err := writePrivateFileAtomic(s.rootDir, "index-*.tmp", s.indexPath, raw); err != nil {
		return fmt.Errorf("save studio index: %w", err)
	}
	return nil
}

func (s *Store) savePrefsLocked() error {
	return s.savePrefsValueLocked(s.prefs)
}

func (s *Store) savePrefsValueLocked(prefs StudioPreferences) error {
	pf := prefsFile{
		Version:     currentPrefsVersion,
		Preferences: prefs,
	}
	raw, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal studio prefs: %w", err)
	}
	if err := writePrivateFileAtomic(s.rootDir, "prefs-*.tmp", s.prefsPath, raw); err != nil {
		return fmt.Errorf("save studio prefs: %w", err)
	}
	return nil
}

func (s *Store) ListProjects() []Project {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Project, len(s.index.Projects))
	copy(out, s.index.Projects)
	return out
}

func (s *Store) GetProject(id string) (Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.index.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

func (s *Store) UpsertProject(p Project) (Project, error) {
	if strings.TrimSpace(p.ID) == "" {
		p.ID = NewID("proj")
	}
	if strings.TrimSpace(p.Name) == "" {
		p.Name = filepath.Base(strings.TrimSpace(p.Path))
	}
	if p.CreatedAtUnix <= 0 {
		p.CreatedAtUnix = time.Now().Unix()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.index.Projects {
		if s.index.Projects[i].ID == p.ID {
			s.index.Projects[i] = p
			replaced = true
			break
		}
	}
	if !replaced {
		s.index.Projects = append(s.index.Projects, p)
	}
	if err := s.saveIndexLocked(); err != nil {
		return Project{}, err
	}
	return p, nil
}

func (s *Store) DeleteProject(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index.Projects = slices.DeleteFunc(s.index.Projects, func(p Project) bool {
		return p.ID == id
	})
	for i := range s.index.Threads {
		if s.index.Threads[i].ProjectID == id {
			s.index.Threads[i].ProjectID = ""
		}
	}
	return s.saveIndexLocked()
}

func (s *Store) ListThreads(agentKind string) []ThreadMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	filter := strings.TrimSpace(agentKind)
	out := make([]ThreadMeta, 0, len(s.index.Threads))
	for _, th := range s.index.Threads {
		if th.Archived {
			continue
		}
		if filter != "" && th.AgentKind != filter {
			continue
		}
		out = append(out, th)
	}
	slices.SortFunc(out, func(a, b ThreadMeta) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		if a.UpdatedAtUnix != b.UpdatedAtUnix {
			if a.UpdatedAtUnix > b.UpdatedAtUnix {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (s *Store) GetThread(id string) (ThreadMeta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if idx, ok := s.threadsByID[id]; ok && idx < len(s.index.Threads) {
		return s.index.Threads[idx], true
	}
	return ThreadMeta{}, false
}

// GetThreadBySessionID resolves a thread by its gateway session ID in O(1) without sorting.
func (s *Store) GetThreadBySessionID(sessionID string) (ThreadMeta, bool) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ThreadMeta{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if idx, ok := s.threadsBySession[sid]; ok && idx < len(s.index.Threads) {
		return s.index.Threads[idx], true
	}
	return ThreadMeta{}, false
}

// GetThreadByWorkDir resolves a thread by its workspace directory in O(1) without sorting.
func (s *Store) GetThreadByWorkDir(workDir string) (ThreadMeta, bool) {
	wd := strings.TrimSpace(workDir)
	if wd == "" {
		return ThreadMeta{}, false
	}
	cleanWD := filepath.Clean(wd)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if idx, ok := s.threadsByWorkDir[cleanWD]; ok && idx < len(s.index.Threads) {
		return s.index.Threads[idx], true
	}
	return ThreadMeta{}, false
}

func (s *Store) UpsertThread(th ThreadMeta) (ThreadMeta, error) {
	now := time.Now().Unix()
	if strings.TrimSpace(th.ID) == "" {
		th.ID = NewID("thr")
	}
	if strings.TrimSpace(th.SessionID) == "" {
		th.SessionID = NewID("sess")
	}
	if strings.TrimSpace(th.SessionToken) == "" {
		th.SessionToken = NewSessionToken()
	}
	if th.WorkspaceMode == "" {
		th.WorkspaceMode = WorkspaceModeWorktree
	}
	if th.PermissionMode == "" {
		th.PermissionMode = "accept_edits"
	}
	if th.RouteScope == "" {
		th.RouteScope = "failover"
	}
	if th.CreatedAtUnix <= 0 {
		th.CreatedAtUnix = now
	}
	th.UpdatedAtUnix = now

	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.index.Threads {
		if s.index.Threads[i].ID == th.ID {
			s.index.Threads[i] = th
			replaced = true
			break
		}
	}
	if !replaced {
		s.index.Threads = append(s.index.Threads, th)
	}
	s.rebuildThreadIndexesLocked()
	if err := s.saveIndexLocked(); err != nil {
		return ThreadMeta{}, err
	}
	return th, nil
}

// TouchThread updates UpdatedAtUnix for an existing thread without overwriting other metadata fields.
func (s *Store) TouchThread(id string, unixSec int64) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	if unixSec <= 0 {
		unixSec = time.Now().Unix()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx, ok := s.threadsByID[id]; ok && idx < len(s.index.Threads) {
		s.index.Threads[idx].UpdatedAtUnix = unixSec
		s.rebuildThreadIndexesLocked()
		return s.saveIndexLocked()
	}
	return nil
}

// MutateThread updates metadata fields on an existing thread in place without changing UpdatedAtUnix.
func (s *Store) MutateThread(id string, fn func(*ThreadMeta)) error {
	if strings.TrimSpace(id) == "" || fn == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx, ok := s.threadsByID[id]; ok && idx < len(s.index.Threads) {
		fn(&s.index.Threads[idx])
		s.rebuildThreadIndexesLocked()
		return s.saveIndexLocked()
	}
	return nil
}

// ForkThread duplicates an existing thread's metadata and persisted JSONL event history
// into a fresh independent thread ID/session.
func (s *Store) ForkThread(srcID, newTitle, workDir, workBranch string, mode WorkspaceMode) (ThreadMeta, error) {
	src, ok := s.GetThread(srcID)
	if !ok {
		return ThreadMeta{}, fmt.Errorf("thread not found: %s", srcID)
	}
	title := strings.TrimSpace(newTitle)
	if title == "" {
		baseTitle := strings.TrimSpace(src.Title)
		if baseTitle == "" {
			baseTitle = "新对话"
		}
		title = baseTitle + " (Fork)"
	}
	cloned := src
	cloned.ID = NewID("thr")
	cloned.SessionID = NewID("sess")
	cloned.SessionToken = NewSessionToken()
	cloned.NativeSessionID = ""
	cloned.Title = title
	cloned.TitleSource = "manual"
	cloned.Pinned = false
	cloned.Archived = false
	cloned.CreatedAtUnix = 0
	cloned.UpdatedAtUnix = 0
	if workDir != "" {
		cloned.WorkDir = workDir
	}
	if workBranch != "" {
		cloned.WorkBranch = workBranch
	}
	if mode != "" {
		cloned.WorkspaceMode = mode
	}
	saved, err := s.UpsertThread(cloned)
	if err != nil {
		return ThreadMeta{}, err
	}
	s.mu.Lock()
	raw, readErr := os.ReadFile(s.threadLogPath(srcID))
	var writeErr error
	if readErr == nil && len(raw) > 0 {
		dstPath := s.threadLogPath(saved.ID)
		if mkErr := os.MkdirAll(filepath.Dir(dstPath), 0o700); mkErr != nil {
			writeErr = mkErr
		} else {
			writeErr = os.WriteFile(dstPath, raw, 0o600)
		}
	}
	s.mu.Unlock()
	if writeErr != nil {
		_ = s.DeleteThread(saved.ID)
		return ThreadMeta{}, fmt.Errorf("copy forked thread history: %w", writeErr)
	}
	return saved, nil
}

func (s *Store) DeleteThread(id string) error {
	s.mu.Lock()
	s.index.Threads = slices.DeleteFunc(s.index.Threads, func(th ThreadMeta) bool {
		return th.ID == id
	})
	s.rebuildThreadIndexesLocked()
	err := s.saveIndexLocked()
	s.mu.Unlock()

	_ = os.Remove(s.threadLogPath(id))
	_ = os.Remove(s.threadCheckpointPath(id))
	return err
}

func (s *Store) ListCustomAgents() []CustomAgentConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]CustomAgentConfig, len(s.index.CustomAgents))
	copy(out, s.index.CustomAgents)
	return out
}

func (s *Store) UpsertCustomAgent(ag CustomAgentConfig) (CustomAgentConfig, error) {
	if strings.TrimSpace(ag.ID) == "" {
		ag.ID = NewID("acp")
	}
	if ag.CreatedAtUnix <= 0 {
		ag.CreatedAtUnix = time.Now().Unix()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := false
	for i := range s.index.CustomAgents {
		if s.index.CustomAgents[i].ID == ag.ID {
			s.index.CustomAgents[i] = ag
			replaced = true
			break
		}
	}
	if !replaced {
		s.index.CustomAgents = append(s.index.CustomAgents, ag)
	}
	if err := s.saveIndexLocked(); err != nil {
		return CustomAgentConfig{}, err
	}
	return ag, nil
}

func (s *Store) DeleteCustomAgent(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index.CustomAgents = slices.DeleteFunc(s.index.CustomAgents, func(a CustomAgentConfig) bool {
		return a.ID == id
	})
	return s.saveIndexLocked()
}

func (s *Store) AddPendingCleanup(entry PendingCleanupEntry) error {
	if entry.AddedAtUnix <= 0 {
		entry.AddedAtUnix = time.Now().Unix()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.index.PendingCleanup {
		if s.index.PendingCleanup[i].WorktreeDir == entry.WorktreeDir {
			s.index.PendingCleanup[i] = entry
			return s.saveIndexLocked()
		}
	}
	s.index.PendingCleanup = append(s.index.PendingCleanup, entry)
	return s.saveIndexLocked()
}

func (s *Store) ListPendingCleanup() []PendingCleanupEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PendingCleanupEntry, len(s.index.PendingCleanup))
	copy(out, s.index.PendingCleanup)
	return out
}

func (s *Store) RemovePendingCleanup(worktreeDir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index.PendingCleanup = slices.DeleteFunc(s.index.PendingCleanup, func(e PendingCleanupEntry) bool {
		return e.WorktreeDir == worktreeDir
	})
	return s.saveIndexLocked()
}

func (s *Store) Preferences() StudioPreferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneStudioPreferences(s.prefs)
}

func (s *Store) UpdatePreferences(fn func(*StudioPreferences)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneStudioPreferences(s.prefs)
	if fn != nil {
		fn(&next)
	}
	if err := s.savePrefsValueLocked(next); err != nil {
		return err
	}
	s.prefs = next
	return nil
}

func (s *Store) threadLogPath(threadID string) string {
	return filepath.Join(s.threadsDir, sanitizeFilename(threadID)+".jsonl")
}

func (s *Store) threadCheckpointPath(threadID string) string {
	return filepath.Join(s.threadsDir, sanitizeFilename(threadID)+".checkpoint.json")
}

// AppendEvent appends one compact block-level record to threads/<threadID>.jsonl.
func (s *Store) AppendEvent(threadID string, ev StoredEvent) error {
	if strings.TrimSpace(threadID) == "" {
		return errors.New("threadID is required")
	}
	if ev.Timestamp <= 0 {
		ev.Timestamp = time.Now().Unix()
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.threadLogPath(threadID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, wErr := f.Write(raw)
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}

// ReadEvents loads all block-level records for a thread (plus any unfinished crash checkpoint).
func (s *Store) ReadEvents(threadID string) ([]StoredEvent, error) {
	s.mu.RLock()
	logPath := s.threadLogPath(threadID)
	cpPath := s.threadCheckpointPath(threadID)
	s.mu.RUnlock()

	var events []StoredEvent
	if f, err := os.Open(logPath); err == nil {
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), maxEventLineBytes)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var ev StoredEvent
			if json.Unmarshal([]byte(line), &ev) == nil {
				events = append(events, ev)
			}
		}
		scanErr := scanner.Err()
		_ = f.Close()
		if scanErr != nil {
			return events, fmt.Errorf("scan thread events: %w", scanErr)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	s.mu.RLock()
	cpRaw, cpErr := os.ReadFile(cpPath)
	s.mu.RUnlock()
	if cpErr == nil && len(cpRaw) > 0 {
		var cp StoredEvent
		if json.Unmarshal(cpRaw, &cp) == nil {
			events = append(events, cp)
		}
	}
	return events, nil
}

// SaveCheckpoint atomically writes a periodic crash-recovery snapshot of an in-progress streaming turn.
func (s *Store) SaveCheckpoint(threadID string, ev StoredEvent) error {
	if strings.TrimSpace(threadID) == "" {
		return errors.New("threadID is required")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cpPath := s.threadCheckpointPath(threadID)
	if err := os.MkdirAll(s.threadsDir, 0o700); err != nil {
		return err
	}
	return writePrivateFileAtomic(s.threadsDir, sanitizeFilename(threadID)+"-cp-*.tmp", cpPath, raw)
}

// ClearCheckpoint deletes the temporary streaming turn checkpoint once turn_complete is committed.
func (s *Store) ClearCheckpoint(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.Remove(s.threadCheckpointPath(threadID))
}

func NewID(prefix string) string {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	return prefix + "_" + hex.EncodeToString(buf)
}

func NewSessionToken() string {
	buf := make([]byte, 32)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func sanitizeFilename(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "thread"
	}
	return b.String()
}
