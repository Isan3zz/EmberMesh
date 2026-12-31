package collector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"embermesh/internal/quota"
)

var modelCatalogSaveMu sync.Mutex

type cachedPoolCatalog struct {
	ProviderKey string   `json:"provider_key"`
	DisplayName string   `json:"display_name"`
	Protocols   []string `json:"protocols,omitempty"`
}

type cachedAccountCatalog struct {
	PlanType          string              `json:"plan_type,omitempty"`
	RecommendedModels []string            `json:"recommended_models,omitempty"`
	Groups            []cachedPoolCatalog `json:"groups,omitempty"`
}

type modelCatalogCacheFile struct {
	Version  int                             `json:"version"`
	Accounts map[string]cachedAccountCatalog `json:"accounts"`
}

// LoadModelCatalogCache loads previously discovered official model lists and pool skeletons
// (with zero FetchedAt and empty Windows so live quota polling still runs immediately).
func LoadModelCatalogCache(path string) map[string]*quota.ActiveUsageSnapshot {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var doc modelCatalogCacheFile
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Accounts) == 0 {
		return nil
	}
	out := make(map[string]*quota.ActiveUsageSnapshot, len(doc.Accounts))
	for authID, acct := range doc.Accounts {
		if strings.TrimSpace(authID) == "" || len(acct.RecommendedModels) == 0 {
			continue
		}
		snap := &quota.ActiveUsageSnapshot{
			PlanType:          acct.PlanType,
			RecommendedModels: append([]string(nil), acct.RecommendedModels...),
		}
		for _, g := range acct.Groups {
			if strings.TrimSpace(g.ProviderKey) == "" {
				continue
			}
			snap.Groups = append(snap.Groups, quota.AntigravityGroupQuota{
				ProviderKey: g.ProviderKey,
				DisplayName: g.DisplayName,
				Protocols:   append([]string(nil), g.Protocols...),
			})
		}
		out[authID] = snap
	}
	return out
}

// SaveModelCatalogCache atomically persists discovered official models and pool skeletons
// (never persisting credentials or stale quota percentages). When cache has no accounts,
// it atomically writes an empty accounts map so deleted accounts do not resurrect on restart.
func SaveModelCatalogCache(path string, cache map[string]*quota.ActiveUsageSnapshot) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	modelCatalogSaveMu.Lock()
	defer modelCatalogSaveMu.Unlock()
	doc := modelCatalogCacheFile{
		Version:  1,
		Accounts: make(map[string]cachedAccountCatalog, len(cache)),
	}
	for authID, snap := range cache {
		if strings.TrimSpace(authID) == "" || snap == nil || len(snap.RecommendedModels) == 0 {
			continue
		}
		entry := cachedAccountCatalog{
			PlanType:          snap.PlanType,
			RecommendedModels: append([]string(nil), snap.RecommendedModels...),
		}
		for _, g := range snap.Groups {
			if strings.TrimSpace(g.ProviderKey) == "" {
				continue
			}
			entry.Groups = append(entry.Groups, cachedPoolCatalog{
				ProviderKey: g.ProviderKey,
				DisplayName: g.DisplayName,
				Protocols:   append([]string(nil), g.Protocols...),
			})
		}
		doc.Accounts[authID] = entry
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "model-cache-*.tmp")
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
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
