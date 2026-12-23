package app

import (
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
)

// The panel's container has a hard limit of memory (mem_limit in its compose file), past which the
// kernel kills the panel, and the Go runtime knows nothing of it: it lets the heap grow to twice what
// is alive. A soft limit below the hard one has it collect harder on the way there, as the node does
// with the server's RAM (internal/node/memory.go).

const (
	// memoryShare is the part of the container's memory the runtime holds itself to: the rest is
	// for what it does not count and for a burst the collector is late for.
	memoryShare = 0.7
	cgroupRoot  = "/sys/fs/cgroup"
)

// cgroupLimits are the files a container reads its own limit in, by the version of cgroups.
var cgroupLimits = []string{"memory.max", "memory/memory.limit_in_bytes"}

// limitMemory gives the runtime the soft limit and returns it. It returns 0 and leaves the runtime as
// it is when the admin set GOMEMLIMIT or root names no limit: a panel outside a container.
func limitMemory(root string) int64 {
	if os.Getenv("GOMEMLIMIT") != "" {
		return 0
	}
	limit := int64(float64(containerMemory(root)) * memoryShare)
	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
	return limit
}

// containerMemory is the hard limit of the container in bytes, 0 for none.
func containerMemory(root string) int64 {
	for _, name := range cgroupLimits {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		// "max" is no limit; the first version writes the largest whole page instead.
		limit, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || limit > math.MaxInt64/2 {
			return 0
		}
		return limit
	}
	return 0
}
