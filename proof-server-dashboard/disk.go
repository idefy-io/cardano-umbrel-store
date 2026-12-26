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
	Path        string  `json:"path"`
	Available   bool    `json:"available"`
	UsedBytes   *uint64 `json:"used_bytes"`
	UsedHuman   string  `json:"used_human,omitempty"`
	FileCount   int     `json:"file_count"`
	FSFreeBytes *uint64 `json:"filesystem_free_bytes,omitempty"`
	FSFreeHuman string  `json:"filesystem_free_human,omitempty"`
	Error       string  `json:"error,omitempty"`
}

type diskCache struct {
	path string
	mu   sync.Mutex
	at   time.Time
	info diskInfo
}

func newDiskCache(path string) *diskCache {
	return &diskCache{path: path}
}

func (c *diskCache) snapshot() diskInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) < 15*time.Second && !c.at.IsZero() {
		return c.info
	}
	c.info = measureZKParams(c.path)
	c.at = time.Now()
	return c.info
}

func measureZKParams(root string) diskInfo {
	info := diskInfo{Path: root}
	if root == "" {
		info.Error = "ZK params path is not set"
		return info
	}
	st, err := os.Stat(root)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	if !st.IsDir() {
		info.Error = "ZK params path is not a directory"
		return info
	}
	info.Available = true

	var used uint64
	files := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			fi, err := d.Info()
			if err == nil && fi.Size() > 0 {
				used += uint64(fi.Size())
				files++
			}
		}
		return nil
	})
	info.UsedBytes = &used
	info.UsedHuman = humanBytes(used)
	info.FileCount = files

	var stat syscall.Statfs_t
	if err := syscall.Statfs(root, &stat); err == nil {
		free := uint64(stat.Bavail) * uint64(stat.Bsize)
		info.FSFreeBytes = &free
		info.FSFreeHuman = humanBytes(free)
	}
	return info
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
