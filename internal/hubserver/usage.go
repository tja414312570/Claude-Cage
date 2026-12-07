package hubserver

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pbnjay/memory"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

type usageEntry struct {
	disk    int64
	checked time.Time
}

type usageKey struct {
	profile string
	legacy  bool
}

const diskUsageLife = time.Minute

// profileDiskUsage is the space the instance's profile occupies on this
// computer: virtual disk, overlays, downloads and window caches. A minute of
// caching keeps the five-second instance poll from walking the same tree.
func (s *Server) profileDiskUsage(profile string, legacy bool) int64 {
	profile = filepath.Clean(profile)
	key := usageKey{profile: profile, legacy: legacy}
	now := time.Now()
	s.usageMu.Lock()
	if entry, ok := s.usage[key]; ok && now.Sub(entry.checked) < diskUsageLife {
		s.usageMu.Unlock()
		return entry.disk
	}
	s.usageMu.Unlock()
	var total int64
	_ = filepath.WalkDir(profile, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if legacy && entry.IsDir() && path != profile && filepath.Dir(path) == profile {
			// A legacy profile is also the Hub root. Shared templates, other
			// instances and platform data are not part of this instance.
			switch entry.Name() {
			case "inst", "base", "hub", "apps", "automation", "locks", "operations", "reinitialize-recovery":
				return filepath.SkipDir
			}
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if info, err := entry.Info(); err == nil {
			size := info.Size()
			if entry.Name() == "disk" || entry.Name() == "diffdisk" {
				if disk, err := cage.DiskImageUsage(filepath.Dir(path)); err == nil && filepath.Clean(disk.Path) == filepath.Clean(path) {
					size = disk.HostAllocatedBytes
				}
			}
			total += size
		}
		return nil
	})
	s.usageMu.Lock()
	if s.usage == nil {
		s.usage = map[usageKey]usageEntry{}
	}
	s.usage[key] = usageEntry{disk: total, checked: now}
	s.usageMu.Unlock()
	return total
}

func guestUsage(profile string) (used, total, diskUsed int64, cpu float64) {
	// A profile can run the main VM and numbered account desktops. Each Lima
	// instance keeps its own fresh observation under state/lima/<id>.
	paths, _ := filepath.Glob(filepath.Join(profile, "state", "lima", "*", "cage-resources.json"))
	for _, path := range paths {
		status, err := cage.ReadResourceStatus(filepath.Dir(path))
		if err != nil || status.Guest == nil {
			continue
		}
		total += int64(status.Guest.Total)
		used += int64(status.Guest.Total - min(status.Guest.Available, status.Guest.Total))
		diskUsed += int64(status.Guest.DiskUsed)
		cpu += status.CPUPercent
	}
	return
}

func (s *Server) usageFor(info instances.Info) instanceUsage {
	usage := instanceUsage{DiskBytes: s.profileDiskUsage(info.Profile, info.Default)}
	if info.State.VM {
		usage.RAMBytes, usage.RAMTotalBytes, usage.GuestDiskUsedBytes, usage.CPUPercent = guestUsage(info.Profile)
	}
	return usage
}

type instanceUsage struct {
	Readiness          string  `json:"readiness,omitempty"`
	DiskBytes          int64   `json:"disk_bytes"`
	RAMBytes           int64   `json:"ram_bytes,omitempty"`
	RAMTotalBytes      int64   `json:"ram_total_bytes,omitempty"`
	GuestDiskUsedBytes int64   `json:"guest_disk_used_bytes,omitempty"`
	CPUPercent         float64 `json:"cpu_percent,omitempty"`
}

type hubSummaryReply struct {
	InstancesTotal      int     `json:"instances_total"`
	InstancesRunning    int     `json:"instances_running"`
	InstancesDiskBytes  int64   `json:"instances_disk_bytes"`
	InstancesRAMBytes   int64   `json:"instances_ram_bytes"`
	InstancesCPUPercent float64 `json:"instances_cpu_percent"`
	HostRAMBytes        uint64  `json:"host_ram_bytes"`
	HostRAMFreeBytes    uint64  `json:"host_ram_free_bytes"`
	HostCPUs            int     `json:"host_cpus"`
	DiskFreeBytes       uint64  `json:"disk_free_bytes"`
	DiskTotalBytes      uint64  `json:"disk_total_bytes"`
	ProxyRunning        bool    `json:"proxy_running"`
	ProxyStateKnown     bool    `json:"proxy_state_known"`
	ProxySampledAt      string  `json:"proxy_sampled_at,omitempty"`
	ProxyUploadTotal    int64   `json:"proxy_upload_total"`
	ProxyDownloadTotal  int64   `json:"proxy_download_total"`
	Updated             string  `json:"updated"`
}

func (s *Server) hubSummary(w http.ResponseWriter, r *http.Request) {
	views, err := s.instanceViews(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	reply := hubSummaryReply{
		InstancesTotal:   len(views),
		HostRAMBytes:     uint64(host.MemGiB()) << 30,
		HostRAMFreeBytes: memory.FreeMemory(),
		HostCPUs:         host.CPUs(),
	}
	if free, ok := host.FreeGiB(s.Root); ok {
		reply.DiskFreeBytes = uint64(max(free, 0)) << 30
	}
	reply.DiskTotalBytes, _ = cage.DiskVolumeTotalBytes(s.Root)
	for _, view := range views {
		reply.InstancesDiskBytes += view.DiskBytes
		if view.State.VM {
			reply.InstancesRunning++
		}
		reply.InstancesRAMBytes += view.RAMBytes
		reply.InstancesCPUPercent += view.CPUPercent
	}
	proxy := s.summaryProxy()
	reply.ProxyRunning, reply.ProxyStateKnown = proxy.running, !proxy.checked.IsZero()
	reply.ProxyUploadTotal, reply.ProxyDownloadTotal = proxy.upload, proxy.download
	if !proxy.trafficAt.IsZero() {
		reply.ProxySampledAt = proxy.trafficAt.UTC().Format(time.RFC3339Nano)
	}
	reply.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	jsonReply(w, reply)
}

type proxySample struct {
	running            bool
	checked, trafficAt time.Time
	upload, download   int64
}

type proxySampleCache struct {
	mu         sync.Mutex
	last       proxySample
	refreshing bool
	attempt    time.Time
}

func (s *Server) summaryProxy() proxySample {
	if s.Proxies == nil {
		return proxySample{}
	}
	cache := &s.proxyStats
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if !cache.refreshing && time.Since(cache.attempt) >= 3*time.Second {
		cache.refreshing = true
		cache.attempt = time.Now()
		go func() {
			ctx, cancel := context.WithTimeout(s.context(), 5*time.Second)
			defer cancel()
			status, statusErr := s.Proxies.Status(ctx)
			connections, trafficErr := s.Proxies.Connections(ctx, "")
			cache.mu.Lock()
			defer cache.mu.Unlock()
			if statusErr == nil {
				cache.last.running, cache.last.checked = status.Running, time.Now()
			}
			if trafficErr == nil {
				cache.last.upload, cache.last.download = connections.Upload, connections.Download
				cache.last.trafficAt = time.Now()
			}
			cache.refreshing = false
		}()
	}
	return cache.last
}
