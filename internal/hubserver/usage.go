package hubserver

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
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

const diskUsageLife = time.Minute

// profileDiskUsage is the space the instance's profile occupies on this
// computer: virtual disk, overlays, downloads and window caches. A minute of
// caching keeps the five-second instance poll from walking the same tree.
func (s *Server) profileDiskUsage(profile string) int64 {
	now := time.Now()
	s.usageMu.Lock()
	if entry, ok := s.usage[profile]; ok && now.Sub(entry.checked) < diskUsageLife {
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
			total += info.Size()
		}
		return nil
	})
	s.usageMu.Lock()
	if s.usage == nil {
		s.usage = map[string]usageEntry{}
	}
	s.usage[profile] = usageEntry{disk: total, checked: now}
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
	usage := instanceUsage{DiskBytes: s.profileDiskUsage(info.Profile)}
	if info.State.VM {
		usage.RAMBytes, usage.RAMTotalBytes, usage.GuestDiskUsedBytes, usage.CPUPercent = guestUsage(info.Profile)
	}
	return usage
}

type instanceUsage struct {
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
	ProxyRunning        bool    `json:"proxy_running"`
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
	for _, view := range views {
		reply.InstancesDiskBytes += view.DiskBytes
		if view.State.VM {
			reply.InstancesRunning++
		}
		reply.InstancesRAMBytes += view.RAMBytes
		reply.InstancesCPUPercent += view.CPUPercent
	}
	if s.Proxies != nil {
		if status, err := s.Proxies.Status(r.Context()); err == nil {
			reply.ProxyRunning = status.Running
		}
		reply.ProxyUploadTotal, reply.ProxyDownloadTotal = s.proxyTraffic(r.Context())
	}
	reply.Updated = time.Now().UTC().Format(time.RFC3339Nano)
	jsonReply(w, reply)
}

func (s *Server) proxyTraffic(ctx context.Context) (upload, download int64) {
	if s.Proxies == nil {
		return 0, 0
	}
	connections, err := s.Proxies.Connections(ctx, "")
	if err != nil {
		return 0, 0
	}
	return connections.Upload, connections.Download
}
