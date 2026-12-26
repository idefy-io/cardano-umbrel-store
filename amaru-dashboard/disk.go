package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type diskInfo struct {
	Path          string   `json:"path"`
	Available     bool     `json:"available"`
	UsedBytes     *uint64  `json:"used_bytes"`
	UsedHuman     string   `json:"used_human,omitempty"`
	BudgetBytes   uint64   `json:"budget_bytes"`
	BudgetGB      float64  `json:"budget_gb"`
	Percent       *float64 `json:"percent_of_budget"`
	FSFreeBytes   *uint64  `json:"filesystem_free_bytes"`
	FSSizeBytes   *uint64  `json:"filesystem_size_bytes"`
	FSFreeHuman   string   `json:"filesystem_free_human,omitempty"`
	ChainPresent  bool     `json:"chain_present"`
	LedgerPresent bool     `json:"ledger_present"`
	Error         string   `json:"error,omitempty"`
}

type diskCache struct {
	path     string
	budgetGB float64
	mu       sync.Mutex
	at       time.Time
	info     diskInfo
}

func newDiskCache(path string, budgetGB float64) *diskCache {
	return &diskCache{path: path, budgetGB: budgetGB}
}

func (c *diskCache) snapshot() diskInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < 20*time.Second && !c.at.IsZero() {
		return c.info
	}
	c.info = measureDisk(c.path, c.budgetGB)
	c.at = time.Now()
	return c.info
}

func measureDisk(root string, budgetGB float64) diskInfo {
	budget := uint64(budgetGB * 1024 * 1024 * 1024)
	info := diskInfo{
		Path:        root,
		BudgetBytes: budget,
		BudgetGB:    budgetGB,
	}
	st, err := os.Stat(root)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	if !st.IsDir() {
		info.Error = "data path is not a directory"
		return info
	}
	info.Available = true
	info.ChainPresent = dirHasEntries(root, "chain.")
	info.LedgerPresent = dirHasEntries(root, "ledger.")

	var used uint64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			fi, err := d.Info()
			if err == nil && fi.Size() > 0 {
				used += uint64(fi.Size())
			}
		}
		return nil
	})
	info.UsedBytes = &used
	info.UsedHuman = humanBytes(used)
	if budget > 0 {
		pct := (float64(used) / float64(budget)) * 100
		info.Percent = &pct
	}

	var stat syscall.Statfs_t
	if err := syscall.Statfs(root, &stat); err == nil {
		free := uint64(stat.Bavail) * uint64(stat.Bsize)
		size := uint64(stat.Blocks) * uint64(stat.Bsize)
		info.FSFreeBytes = &free
		info.FSSizeBytes = &size
		info.FSFreeHuman = humanBytes(free)
	}
	return info
}

func dirHasEntries(root, prefix string) bool {
	ents, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.IsDir() && stringsHasPrefixFold(e.Name(), prefix) {
			p := filepath.Join(root, e.Name())
			if _, err := os.Stat(filepath.Join(p, "CURRENT")); err == nil {
				return true
			}
			if _, err := os.Stat(filepath.Join(p, "IDENTITY")); err == nil {
				return true
			}
			// Present on disk even if not yet a complete RocksDB.
			sub, err := os.ReadDir(p)
			if err == nil && len(sub) > 0 {
				return true
			}
		}
	}
	return false
}

func stringsHasPrefixFold(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	return s[:len(prefix)] == prefix
}

func humanBytes(n uint64) string {
	const (
		kb = 1024
		mb = kb * 1024
		gb = mb * 1024
		tb = gb * 1024
	)
	switch {
	case n >= tb:
		return fmt.Sprintf("%.2f TiB", float64(n)/float64(tb))
	case n >= gb:
		return fmt.Sprintf("%.2f GiB", float64(n)/float64(gb))
	case n >= mb:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.0f KiB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
