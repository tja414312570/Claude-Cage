package hubserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/filelock"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

type portForwardView struct {
	HostIP    string `json:"host_ip,omitempty"`
	HostPort  int    `json:"host_port,omitempty"`
	GuestIP   string `json:"guest_ip,omitempty"`
	GuestPort int    `json:"guest_port,omitempty"`
	Proto     string `json:"proto,omitempty"`
}

type networkView struct {
	PublicIP      string            `json:"public_ip,omitempty"`
	GuestIP       string            `json:"guest_ip,omitempty"`
	Country       string            `json:"country,omitempty"`
	Region        string            `json:"region,omitempty"`
	City          string            `json:"city,omitempty"`
	Timezone      string            `json:"timezone,omitempty"`
	NetworkOpen   bool              `json:"network_open"`
	NetworkPaused bool              `json:"network_paused"`
	NetworkError  string            `json:"network_error,omitempty"`
	ControllerErr string            `json:"controller_error,omitempty"`
	DNSURL        string            `json:"dns_url,omitempty"`
	DNSFallback   []string          `json:"dns_fallback,omitempty"`
	DNSBootstrap  []string          `json:"dns_bootstrap,omitempty"`
	ProxyName     string            `json:"proxy_name,omitempty"`
	ProxyPort     int               `json:"proxy_port,omitempty"`
	ProxyRunning  bool              `json:"proxy_running"`
	UploadTotal   int64             `json:"upload_total"`
	DownloadTotal int64             `json:"download_total"`
	GuestUpload   int64             `json:"guest_upload_total,omitempty"`
	GuestDownload int64             `json:"guest_download_total,omitempty"`
	GuestStats    bool              `json:"guest_stats_available"`
	PortForwards  []portForwardView `json:"port_forwards"`
}

func (s *Server) instanceNetwork(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	view := networkView{PortForwards: readPortForwards(s.Instances.Profile(inst))}
	if config, err := cage.Load(s.Instances.ConfigPath(inst)); err == nil {
		view.DNSURL = config.DNSURL
		view.DNSFallback = config.DNS.FallbackURLs()
		view.DNSBootstrap = config.DNS.BootstrapURLs()
	}
	if s.Proxies != nil {
		if listener, err := s.Proxies.Find(inst.Proxy); err == nil {
			view.ProxyName, view.ProxyPort = listener.Name, listener.Port
		}
		if connections, err := s.Proxies.Connections(ctx, inst.Proxy); err == nil {
			view.ProxyRunning = connections.Running
			view.UploadTotal, view.DownloadTotal = connections.Upload, connections.Download
		}
	}
	running := true
	if state, stateErr := s.Instances.Controller.State(ctx, s.Instances.Profile(inst)); stateErr != nil {
		view.ControllerErr = stateErr.Error()
		running = false
	} else if !state.Running() {
		running = false
	}
	if running {
		if controller, err := openDirectController(ctx, s.Instances.Profile(inst)); err != nil {
			view.ControllerErr = err.Error()
		} else if raw, _, err := controller.do(ctx, http.MethodGet, "/api/status", nil); err != nil {
			view.ControllerErr = err.Error()
		} else {
			var status struct {
				Location      *workbench.Location `json:"location"`
				NetworkOpen   bool                `json:"network_open"`
				NetworkPaused bool                `json:"network_paused"`
				NetworkError  string              `json:"network_error"`
			}
			if json.Unmarshal(raw, &status) == nil {
				view.NetworkOpen, view.NetworkPaused, view.NetworkError = status.NetworkOpen, status.NetworkPaused, status.NetworkError
				if status.Location != nil {
					view.PublicIP, view.Country, view.Region = status.Location.IP, status.Location.Country, status.Location.Region
					view.City, view.Timezone = status.Location.City, status.Location.Timezone
				}
			} else {
				view.ControllerErr = "实例控制器返回了无效状态"
			}
			if rawIP, _, execErr := controller.do(ctx, http.MethodPost, "/api/guest/exec", map[string]any{
				"command":         `ip=$(hostname -I | awk '{print $1}'); read rx tx < <(awk 'NR>2 {gsub(":"," "); if ($1!="lo") {rx+=$2; tx+=$10}} END {print rx+0, tx+0}' /proc/net/dev); printf '%s %s %s\n' "$ip" "$rx" "$tx"`,
				"timeout_seconds": 5, "max_output_bytes": 4096,
			}); execErr == nil {
				var result struct {
					ExitCode int    `json:"exit_code"`
					Stdout   string `json:"stdout"`
				}
				if json.Unmarshal(rawIP, &result) == nil && result.ExitCode == 0 {
					if fields := strings.Fields(result.Stdout); len(fields) > 0 {
						view.GuestIP = fields[0]
					}
					if fields := strings.Fields(result.Stdout); len(fields) >= 3 {
						view.GuestDownload, _ = strconv.ParseInt(fields[1], 10, 64)
						view.GuestUpload, _ = strconv.ParseInt(fields[2], 10, 64)
						view.GuestStats = true
					}
				}
			}
		}
	}
	jsonReply(w, view)
}

func (s *Server) instanceNetworkCheck(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	controller, err := openDirectController(ctx, s.Instances.Profile(inst))
	if err != nil {
		requestError(w, err)
		return
	}
	raw, _, err := controller.do(ctx, http.MethodPost, "/api/safety/check", map[string]any{})
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (s *Server) instanceNetworkUpdate(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Action       string            `json:"action"`
		DNSURL       string            `json:"dns_url"`
		PortForwards []portForwardView `json:"port_forwards"`
	}
	if !readJSON(w, r, &in, 8<<10) {
		return
	}
	switch in.Action {
	case "set-dns":
		if _, _, err := s.Instances.UpdateSettings(r.Context(), inst.ID, instances.SettingsPatch{DNSURL: &in.DNSURL}); err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "applies_on_next_start": true, "dns_url": strings.TrimSpace(in.DNSURL)})
		return
	case "set-port-forwards":
		err := s.Instances.WithStopped(r.Context(), inst.ID, func(current instances.Instance) error {
			release, err := filelock.Acquire(r.Context(), filepath.Join(Dir(s.Root), "ports.lock"), 5*time.Second, "主机转发端口正在修改")
			if err != nil {
				return err
			}
			defer release()
			others, err := s.Instances.Registered()
			if err != nil {
				return err
			}
			for _, other := range others {
				if other.ID == current.ID {
					continue
				}
				for _, existing := range readPortForwards(s.Instances.Profile(other)) {
					for _, wanted := range in.PortForwards {
						if portConflict(existing, wanted) {
							return fmt.Errorf("主机端口 %d 已被实例“%s”保留", wanted.HostPort, other.Name)
						}
					}
				}
			}
			return writePortForwards(s.Instances.Profile(current), in.PortForwards)
		})
		if err != nil {
			requestError(w, err)
			return
		}
		jsonReply(w, map[string]any{"ok": true, "applies_on_next_start": true, "port_forwards": in.PortForwards})
		return
	default:
		requestError(w, errors.New("不支持的实例网络操作"))
		return
	}
}

type limaPortForward struct {
	GuestIP   string `yaml:"guestIP"`
	GuestPort int    `yaml:"guestPort"`
	HostIP    string `yaml:"hostIP"`
	HostPort  int    `yaml:"hostPort"`
	Proto     string `yaml:"proto"`
}

func readPortForwards(profile string) []portForwardView {
	file := instanceLimaConfig(profile)
	if file == "" {
		return []portForwardView{}
	}
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) > 4<<20 {
		return []portForwardView{}
	}
	var config struct {
		PortForwards []limaPortForward `yaml:"portForwards"`
	}
	if yaml.Unmarshal(raw, &config) != nil {
		return []portForwardView{}
	}
	out := make([]portForwardView, 0, len(config.PortForwards))
	for _, forward := range config.PortForwards {
		if forward.HostPort == 0 && forward.GuestPort == 0 {
			continue
		}
		out = append(out, portForwardView{
			HostIP: forward.HostIP, HostPort: forward.HostPort,
			GuestIP: forward.GuestIP, GuestPort: forward.GuestPort, Proto: forward.Proto,
		})
	}
	return out
}

func instanceLimaConfig(profile string) string {
	home, err := cage.ProfileLimaHome(profile, false)
	if err != nil {
		return ""
	}
	file := filepath.Join(home, cage.InstanceName(profile, cage.EnvironmentDir(profile)), "lima.yaml")
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return file
}

func portConflict(a, b portForwardView) bool {
	protocol := func(n string) string {
		if n = strings.ToLower(strings.TrimSpace(n)); n == "" {
			return "tcp"
		}
		return n
	}
	if a.HostPort == 0 || a.HostPort != b.HostPort || protocol(a.Proto) != protocol(b.Proto) {
		return false
	}
	x, y := net.ParseIP(a.HostIP), net.ParseIP(b.HostIP)
	return a.HostIP == "" || b.HostIP == "" || x.IsUnspecified() || y.IsUnspecified() || (x != nil && x.Equal(y))
}

func writePortForwards(profile string, forwards []portForwardView) error {
	file := instanceLimaConfig(profile)
	if file == "" {
		return errors.New("实例还没有虚拟机配置，无法设置端口转发")
	}
	seen := map[string]bool{}
	clean := make([]limaPortForward, 0, len(forwards))
	for _, forward := range forwards {
		forward.Proto = strings.ToLower(strings.TrimSpace(forward.Proto))
		if forward.Proto == "" {
			forward.Proto = "tcp"
		}
		if forward.Proto != "tcp" && forward.Proto != "udp" {
			return errors.New("端口转发协议只能是 tcp 或 udp")
		}
		if forward.HostPort < 1 || forward.HostPort > 65535 || forward.GuestPort < 1 || forward.GuestPort > 65535 {
			return errors.New("转发端口需在 1 到 65535 之间")
		}
		if forward.HostIP != "" && net.ParseIP(forward.HostIP) == nil {
			return errors.New("转发监听地址不是有效 IP")
		}
		if forward.GuestIP != "" && net.ParseIP(forward.GuestIP) == nil {
			return errors.New("客机目标地址不是有效 IP")
		}
		key := forward.Proto + "|" + forward.HostIP + "|" + strconv.Itoa(forward.HostPort)
		if seen[key] {
			return errors.New("转发监听地址和端口重复")
		}
		seen[key] = true
		clean = append(clean, limaPortForward{
			HostIP: forward.HostIP, HostPort: forward.HostPort,
			GuestIP: forward.GuestIP, GuestPort: forward.GuestPort, Proto: forward.Proto,
		})
	}
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) > 4<<20 {
		if err == nil {
			err = errors.New("虚拟机配置过大")
		}
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return errors.New("虚拟机配置不是有效 YAML")
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return errors.New("虚拟机配置不是 YAML 映射")
	}
	root := document.Content[0]
	var value yaml.Node
	if err := value.Encode(clean); err != nil {
		return err
	}
	found := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "portForwards" {
			root.Content[i+1] = &value
			found = true
			break
		}
	}
	if !found {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "portForwards"},
			&value,
		)
	}
	encoded, err := yaml.Marshal(&document)
	if err != nil {
		return err
	}
	return managedproxy.Write(file, encoded)
}
