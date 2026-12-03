package workbench

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

// instanceServer is a test server whose instance list is private to the test
// and whose `cage` executable cannot be run.
func instanceServer(t *testing.T) (*Server, string) {
	t.Helper()
	root, err := os.MkdirTemp("", "ci")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	root = filepath.Join(root, "c")
	t.Setenv(instances.RootEnv, root)
	previousExe, previousCheck := instanceExecutable, instanceCheckPaths
	instanceExecutable = filepath.Join(root, "no-such-cage")
	instanceCheckPaths = func(string) error { return nil }
	t.Cleanup(func() { instanceExecutable, instanceCheckPaths = previousExe, previousCheck })
	return testServer(t), root
}

type instanceList struct {
	Current   string `json:"current"`
	Instances []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Current   bool   `json:"current"`
		Default   bool   `json:"default"`
		Operation *struct {
			Kind    string `json:"kind"`
			Running bool   `json:"running"`
			Error   string `json:"error"`
		} `json:"operation"`
	} `json:"instances"`
}

func listInstances(t *testing.T, s *Server) instanceList {
	t.Helper()
	w := request(s, "GET", "/api/instances", "", "", true)
	if w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var out instanceList
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("list: %v: %s", err, w.Body.String())
	}
	return out
}

func instancePost(s *Server, body string) (int, string) {
	w := request(s, "POST", "/api/instances", s.origin, body, true)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func createInstance(t *testing.T, s *Server, name string) string {
	t.Helper()
	code, body := instancePost(s, `{"action":"create","name":"`+name+`"}`)
	if code != 200 {
		t.Fatalf("create %s: %d %s", name, code, body)
	}
	var inst struct{ ID string }
	if err := json.Unmarshal([]byte(body), &inst); err != nil || inst.ID == "" {
		t.Fatalf("create reply %q: %v", body, err)
	}
	return inst.ID
}

// waitOperation waits until the operation on id is no longer running and
// returns what the list then says about it.
func waitOperation(t *testing.T, s *Server, id string) (kind, failure string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		for _, inst := range listInstances(t, s).Instances {
			if inst.ID != id {
				continue
			}
			found = true
			if inst.Operation != nil && !inst.Operation.Running {
				return inst.Operation.Kind, inst.Operation.Error
			}
			if inst.Operation == nil {
				return "", ""
			}
		}
		if !found { // deleted
			return "", ""
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the operation did not finish")
	return "", ""
}

func TestInstancesNeedSessionAndOrigin(t *testing.T) {
	s, _ := instanceServer(t)
	if w := request(s, "GET", "/api/instances", "", "", false); w.Code != 401 {
		t.Errorf("no session: %d", w.Code)
	}
	for _, origin := range []string{"", "https://attacker.example", "http://127.0.0.1:18080"} {
		if w := request(s, "POST", "/api/instances", origin, `{"action":"create","name":"x"}`, true); w.Code != 403 {
			t.Errorf("origin %q: %d", origin, w.Code)
		}
	}
	if len(listInstances(t, s).Instances) != 1 {
		t.Error("a refused request changed the list")
	}
}

func TestInstancesCreateRenameAndList(t *testing.T) {
	s, _ := instanceServer(t)
	id := createInstance(t, s, "工作")
	list := listInstances(t, s)
	if len(list.Instances) != 2 || !list.Instances[0].Default || list.Instances[1].ID != id || list.Instances[1].Name != "工作" {
		t.Fatalf("list: %+v", list)
	}
	if code, body := instancePost(s, `{"action":"create","name":"工作"}`); code != 400 {
		t.Errorf("duplicate name: %d %s", code, body)
	}
	if code, body := instancePost(s, `{"action":"rename","instance":"`+id+`","name":"家"}`); code != 200 {
		t.Fatalf("rename: %d %s", code, body)
	}
	if got := listInstances(t, s).Instances[1].Name; got != "家" {
		t.Errorf("name = %q", got)
	}
}

func TestInstanceActionsRejectBadInput(t *testing.T) {
	s, _ := instanceServer(t)
	for body, want := range map[string]int{
		`{"action":"explode"}`:                     400,
		`{"action":"start","instance":"nothing"}`:  400,
		`{"action":"create","name":"a","extra":1}`: 400,
		`{"action":"create","name":"default"}`:     400,
		`{"action":"delete","instance":"default"}`: 400,
		`not json`: 400,
		`{"action":"rename","instance":"default","name":"x"}`: 400,
	} {
		if code, msg := instancePost(s, body); code != want {
			t.Errorf("%s: %d %s", body, code, msg)
		}
	}
	s.clientOnly = true
	if w := request(s, "GET", "/api/instances", "", "", true); w.Code != 404 {
		t.Errorf("client-only workbench: %d", w.Code)
	}
}

func TestInstanceDeleteNeedsTheExactName(t *testing.T) {
	s, _ := instanceServer(t)
	id := createInstance(t, s, "离开")
	if code, _ := instancePost(s, `{"action":"delete","instance":"`+id+`"}`); code != 400 {
		t.Errorf("no confirmation: %d", code)
	}
	if code, _ := instancePost(s, `{"action":"delete","instance":"`+id+`","confirm_name":"别的"}`); code != 400 {
		t.Errorf("wrong confirmation: %d", code)
	}
	if len(listInstances(t, s).Instances) != 2 {
		t.Fatal("an unconfirmed delete removed the instance")
	}
	if code, body := instancePost(s, `{"action":"delete","instance":"`+id+`","confirm_name":"离开"}`); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	waitOperation(t, s, id)
	if list := listInstances(t, s); len(list.Instances) != 1 {
		t.Errorf("still listed: %+v", list)
	}
}

func TestInstanceFailureIsReportedInTheList(t *testing.T) {
	s, _ := instanceServer(t)
	id := createInstance(t, s, "坏的")
	if code, body := instancePost(s, `{"action":"start","instance":"`+id+`"}`); code != 200 {
		t.Fatalf("start: %d %s", code, body)
	}
	kind, failure := waitOperation(t, s, id)
	if kind != "start" || failure == "" {
		t.Errorf("operation = %q %q; the missing executable should be reported", kind, failure)
	}
}

func TestInstanceCloneFailureLeavesNoCopy(t *testing.T) {
	s, _ := instanceServer(t)
	id := createInstance(t, s, "源")
	if code, body := instancePost(s, `{"action":"clone","instance":"`+id+`","name":"副本"}`); code != 200 {
		t.Fatalf("clone: %d %s", code, body)
	}
	if _, failure := waitOperation(t, s, id); failure == "" {
		t.Error("the failed clone was not reported")
	}
	for _, inst := range listInstances(t, s).Instances {
		if inst.Name == "副本" {
			t.Errorf("a failed clone left %+v", inst)
		}
	}
}

func TestOneOperationPerInstanceAtATime(t *testing.T) {
	s, _ := instanceServer(t)
	id := createInstance(t, s, "忙")
	finish, ok := s.instanceOps.begin(id, "start")
	if !ok {
		t.Fatal("begin refused on an idle instance")
	}
	code, _ := instancePost(s, `{"action":"stop","instance":"`+id+`"}`)
	if code != http.StatusConflict {
		t.Errorf("second operation: %d", code)
	}
	finish(nil)
	if _, ok = s.instanceOps.begin(id, "stop"); !ok {
		t.Error("the finished operation still blocks")
	}
}

// The workbench of an instance is served by that instance's own service:
// stopping or deleting it from there would cut the page off.
func TestInstanceCannotStopOrDeleteItself(t *testing.T) {
	s, root := instanceServer(t)
	id := createInstance(t, s, "我")
	other := createInstance(t, s, "别人")
	s.profile = filepath.Join(root, "inst", id)
	if got := listInstances(t, s).Current; got != id {
		t.Fatalf("current = %q, want %q", got, id)
	}
	for _, action := range []string{"stop", "restart", "delete", "start", "open"} {
		body := `{"action":"` + action + `","instance":"` + id + `","confirm_name":"我"}`
		if code, _ := instancePost(s, body); code != 400 {
			t.Errorf("%s of the current instance: %d", action, code)
		}
	}
	if len(listInstances(t, s).Instances) != 3 {
		t.Fatal("the current instance was deleted")
	}
	// Others remain manageable from here.
	if code, body := instancePost(s, `{"action":"delete","instance":"`+other+`","confirm_name":"别人"}`); code != 200 {
		t.Errorf("delete another: %d %s", code, body)
	}
	waitOperation(t, s, other)
}

func TestInstanceFailureExpires(t *testing.T) {
	var ops instanceOperations
	finish, _ := ops.begin("a", "start")
	finish(os.ErrNotExist)
	now := time.Now()
	if got := ops.snapshot(now); got["a"].Error == "" {
		t.Error("a fresh failure is hidden")
	}
	if got := ops.snapshot(now.Add(instanceFailureKeep + time.Second)); len(got) != 0 {
		t.Errorf("an old failure remains: %+v", got)
	}
	finish, _ = ops.begin("b", "stop")
	finish(nil)
	if got := ops.snapshot(now); len(got) != 0 {
		t.Errorf("a success is shown as an operation: %+v", got)
	}
}
