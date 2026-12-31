package config

import (
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// CacheSizes returns the SQLite writer cache and graph cache budgets. A
// budget left unset is lowered to fit a memory limit: a quarter of it for
// the writer cache and an eighth for the graph cache. limit 0 means none.
func (c *Config) CacheSizes(limit int64) (sqlite, graph int64, err error) {
	if sqlite, err = c.SQLiteCacheBytes(); err != nil {
		return 0, 0, err
	}
	if graph, err = c.GraphCacheBytes(); err != nil {
		return 0, 0, err
	}
	if limit > 0 {
		if c.sqliteCacheDefaulted || strings.TrimSpace(c.SQLiteCacheMB) == "" {
			sqlite = min(sqlite, limit/4)
		}
		if c.graphCacheDefaulted || strings.TrimSpace(c.GraphCacheMB) == "" {
			graph = min(graph, limit/8)
		}
	}
	return sqlite, graph, nil
}

// MemoryLimit returns the cgroup memory limit of this process in bytes, or
// 0 when there is none or it cannot be read.
func MemoryLimit() int64 {
	return memoryLimit("/")
}

func memoryLimit(root string) int64 {
	self, err := os.ReadFile(filepath.Join(root, "proc/self/cgroup"))
	if err != nil {
		return 0
	}
	var limit int64
	consider := func(dir, file, group string) {
		// A parent's limit binds too.
		for g := path.Clean("/" + group); ; g = path.Dir(g) {
			raw, err := os.ReadFile(filepath.Join(root, dir, g, file))
			if err == nil {
				// cgroup v1 reports "unlimited" as a number near 2^63.
				if n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil && n > 0 && n < 1<<60 && (limit == 0 || n < limit) {
					limit = n
				}
			}
			if g == "/" {
				return
			}
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(string(self)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" && parts[1] == "" {
			consider("sys/fs/cgroup", "memory.max", parts[2])
		} else if strings.Contains(","+parts[1]+",", ",memory,") {
			consider("sys/fs/cgroup/memory", "memory.limit_in_bytes", parts[2])
		}
	}
	return limit
}
