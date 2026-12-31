package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCacheSizes(t *testing.T) {
	for _, tc := range []struct {
		sqlite, graph       string
		limit, wantS, wantG int64
	}{
		{"", "", 0, 1024, 256},
		{"", "", 16384, 1024, 256},
		{"", "", 1024, 256, 128},
		{"900", "200", 1024, 900, 200},
		{"", "0", 1024, 256, 0},
	} {
		c := &Config{SQLiteCacheMB: tc.sqlite, GraphCacheMB: tc.graph}
		s, g, err := c.CacheSizes(tc.limit << 20)
		if err != nil || s != tc.wantS<<20 || g != tc.wantG<<20 {
			t.Errorf("%+v = %d, %d, %v", tc, s>>20, g>>20, err)
		}
	}
}

func TestMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		files map[string]string
		want  int64
	}{
		{nil, 0},
		{map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "max\n"}, 0},
		{map[string]string{"proc/self/cgroup": "0::/\n", "sys/fs/cgroup/memory.max": "536870912\n"}, 512 << 20},
		{map[string]string{"proc/self/cgroup": "0::/a/b\n", "sys/fs/cgroup/a/memory.max": "1073741824", "sys/fs/cgroup/a/b/memory.max": "max"}, 1 << 30},
		{map[string]string{"proc/self/cgroup": "5:memory:/x\n", "sys/fs/cgroup/memory/memory.limit_in_bytes": "2147483648"}, 2 << 30},
		{map[string]string{"proc/self/cgroup": "5:memory:/\n", "sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712"}, 0},
	} {
		root := t.TempDir()
		for name, body := range tc.files {
			p := filepath.Join(root, name)
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte(body), 0o644)
		}
		if got := memoryLimit(root); got != tc.want {
			t.Errorf("%v = %d, want %d", tc.files, got, tc.want)
		}
	}
}

func TestLoadedCacheDefaultsFitLimit(t *testing.T) {
	t.Setenv("TSFLOW_SQLITE_CACHE_MB", "")
	t.Setenv("TSFLOW_GRAPH_CACHE_MB", "256")
	s, g, err := Load().CacheSizes(1 << 30)
	if err != nil || s != 256<<20 || g != 256<<20 {
		t.Errorf("= %d, %d, %v", s>>20, g>>20, err)
	}
}
