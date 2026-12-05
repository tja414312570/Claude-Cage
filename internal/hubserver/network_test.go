package hubserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"go.yaml.in/yaml/v3"
)

func TestNetworkPortForwardsPreserveOtherLimaSettings(t *testing.T) {
	s, _ := testServer(t)
	inst, err := s.Instances.Create("cage-01", "0000000a")
	if err != nil {
		t.Fatal(err)
	}
	profile := s.Instances.Profile(inst)
	vm := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	dir := filepath.Join(profile, "state", "lima", vm)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "lima.yaml")
	if err := os.WriteFile(configPath, []byte("vmType: qemu\ncpus: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := do(s, "POST", "/api/instances/"+inst.ID+"/network",
		`{"action":"set-port-forwards","port_forwards":[{"host_ip":"127.0.0.1","host_port":8080,"guest_ip":"127.0.0.1","guest_port":3000,"proto":"tcp"}]}`, true)
	if w.Code != 200 {
		t.Fatalf("set forwards: %d %s", w.Code, w.Body.String())
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		VMType       string            `yaml:"vmType"`
		CPUs         int               `yaml:"cpus"`
		PortForwards []limaPortForward `yaml:"portForwards"`
	}
	if yaml.Unmarshal(raw, &config) != nil || config.VMType != "qemu" || config.CPUs != 2 || len(config.PortForwards) != 1 {
		t.Fatalf("rewritten lima config:\n%s", raw)
	}
	forward := config.PortForwards[0]
	if forward.HostPort != 8080 || forward.GuestPort != 3000 || forward.Proto != "tcp" {
		t.Fatalf("forward = %+v", forward)
	}
	w = do(s, "GET", "/api/instances/"+inst.ID+"/network", "", true)
	if w.Code != 200 {
		t.Fatalf("network: %d %s", w.Code, w.Body.String())
	}
	var view struct {
		PortForwards []portForwardView `json:"port_forwards"`
	}
	if json.Unmarshal(w.Body.Bytes(), &view) != nil || len(view.PortForwards) != 1 || view.PortForwards[0].HostPort != 8080 {
		t.Fatalf("network view = %s", w.Body.String())
	}
}
