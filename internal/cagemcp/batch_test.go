package cagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
)

func (f *fakeInstances) Registered() ([]instances.Instance, error) { return f.list, nil }

func (f *fakeProxies) CreateNodes(_ context.Context, nodes []string, prefix string) ([]proxyhub.ProxyView, []proxyhub.BatchFailure, error) {
	if len(nodes) == 0 {
		return nil, nil, errors.New("请选择至少一个节点")
	}
	created := []proxyhub.ProxyView{}
	failed := []proxyhub.BatchFailure{}
	for _, node := range nodes {
		if node == "used" {
			failed = append(failed, proxyhub.BatchFailure{NodeID: node, Error: "这个节点已经有代理"})
			continue
		}
		created = append(created, proxyhub.ProxyView{ID: "p-" + node, Name: prefix + node, Node: node})
	}
	return created, failed, nil
}

func (f *fakeProxies) DeleteMany(_ context.Context, sels []string) ([]proxyhub.ProxyView, []proxyhub.BatchFailure, error) {
	f.deleted = append(f.deleted, sels...)
	views := []proxyhub.ProxyView{}
	for _, sel := range sels {
		views = append(views, proxyhub.ProxyView{ID: sel})
	}
	return views, []proxyhub.BatchFailure{}, nil
}

// batchInstances adds running state and recorded stops to fakeInstances.
type batchInstances struct {
	*fakeInstances
	running map[string]bool
	stopped []string
	failID  string
}

func (b *batchInstances) List(context.Context) ([]instances.Info, error) {
	var out []instances.Info
	for _, inst := range b.list {
		out = append(out, instances.Info{Instance: inst, State: instances.State{VM: b.running[inst.ID]}})
	}
	return out, nil
}

func (b *batchInstances) Stop(_ context.Context, sel string, _, _ io.Writer) error {
	b.stopped = append(b.stopped, sel)
	return nil
}

func (b *batchInstances) Delete(ctx context.Context, id string) error {
	if b.running[id] {
		return errors.New("实例仍在运行")
	}
	if id == b.failID {
		return errors.New("磁盘被占用")
	}
	return b.fakeInstances.Delete(ctx, id)
}

func connectBatch(t *testing.T, inst Instances, proxies Proxies) *mcp.ClientSession {
	t.Helper()
	server := &Server{Instances: inst, Proxies: proxies, Call: func(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
		return nil, nil
	}}
	a, b := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go server.Run(ctx, a)
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func failedCall(r *mcp.CallToolResult, err error) bool { return err != nil || r.IsError }

func TestBatchToolsAreListedAndMarked(t *testing.T) {
	s := connectBatch(t, &fakeInstances{}, &fakeProxies{})
	tools := map[string]*mcp.Tool{}
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tool.Name] = tool
	}
	for name, destructive := range map[string]bool{
		"instance_batch_create": false, "instance_batch_delete": true,
		"instance_batch_start": false, "instance_batch_stop": false, "instance_batch_restart": false,
		"instance_batch_set_proxy": false,
		"proxy_batch_create":       false, "proxy_batch_delete": true,
	} {
		tool := tools[name]
		if tool == nil {
			t.Fatalf("tool %s missing", name)
		}
		marked := tool.Annotations != nil && tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint
		if marked != destructive {
			t.Errorf("%s destructive=%v, want %v", name, marked, destructive)
		}
	}
	// Proxy batch tools need proxy management, like the other proxy tools.
	s = connectBatch(t, &fakeInstances{}, nil)
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(tool.Name, "proxy_batch_") {
			t.Fatalf("%s listed without proxy management", tool.Name)
		}
	}
}

func TestInstanceBatchCreateUsesTheHubNaming(t *testing.T) {
	fake := &fakeInstances{list: []instances.Instance{{ID: "x1", Name: "lab-01"}, {ID: "x2", Name: "lab-03"}}}
	s := connectBatch(t, fake, nil)
	r, err := run(t, s, "instance_batch_create", map[string]any{"proxies": []string{"tokyo", "osaka", "tokyo"}, "count": 2, "prefix": "lab"})
	if failedCall(r, err) {
		t.Fatalf("batch create: %v %+v", err, r)
	}
	var reply struct {
		Created []instances.Instance `json:"created"`
		Failed  []any                `json:"failed"`
	}
	if err := json.Unmarshal([]byte(firstText(t, r)), &reply); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, inst := range reply.Created {
		got = append(got, inst.Name+"@"+inst.Proxy)
	}
	want := "lab-04@tokyo lab-05@tokyo lab-06@osaka lab-07@osaka"
	if strings.Join(got, " ") != want || len(reply.Failed) != 0 {
		t.Fatalf("created %v failed %v, want %s", got, reply.Failed, want)
	}
	for _, bad := range []map[string]any{
		{"proxies": []string{}},
		{"proxies": []string{"tokyo"}, "count": 21},
		{"proxies": []string{"tokyo"}, "count": -1},
	} {
		if r, err := run(t, s, "instance_batch_create", bad); !failedCall(r, err) {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestInstanceBatchDeleteRefusesRunningAndContinues(t *testing.T) {
	fake := &batchInstances{
		fakeInstances: &fakeInstances{list: []instances.Instance{{ID: "aa11", Name: "one"}, {ID: "bb22", Name: "two"}, {ID: "cc33", Name: "three"}}},
		running:       map[string]bool{"bb22": true},
		failID:        "cc33",
	}
	s := connectBatch(t, fake, nil)
	if r, err := run(t, s, "instance_batch_delete", map[string]any{"instances": []string{"one", "two"}, "confirm_names": []string{"one"}}); !failedCall(r, err) {
		t.Fatal("accepted incomplete confirm_names")
	}
	if r, err := run(t, s, "instance_batch_delete", map[string]any{"instances": []string{"one", "missing"}, "confirm_names": []string{"one", "missing"}}); !failedCall(r, err) {
		t.Fatal("accepted an unknown instance")
	}
	if len(fake.deleted) != 0 || len(fake.stopped) != 0 {
		t.Fatalf("acted before confirmation: deleted %v stopped %v", fake.deleted, fake.stopped)
	}
	r, err := run(t, s, "instance_batch_delete", map[string]any{"instances": []string{"one", "bb22", "three", "one"}, "confirm_names": []string{"three", "one", "two"}})
	if failedCall(r, err) {
		t.Fatalf("batch delete: %v %+v", err, r)
	}
	var reply struct {
		Deleted []batchDeleted       `json:"deleted"`
		Failed  []batchDeleteFailure `json:"failed"`
	}
	if err := json.Unmarshal([]byte(firstText(t, r)), &reply); err != nil {
		t.Fatal(err)
	}
	if len(fake.stopped) != 0 {
		t.Fatalf("deletion stopped a running instance: %v", fake.stopped)
	}
	if strings.Join(fake.deleted, ",") != "aa11" || len(reply.Deleted) != 1 {
		t.Fatalf("deleted %v reply %+v", fake.deleted, reply.Deleted)
	}
	if len(reply.Failed) != 2 || reply.Failed[0].Name != "two" || reply.Failed[1].Name != "three" ||
		!strings.Contains(reply.Failed[1].Error, "磁盘被占用") {
		t.Fatalf("failed %+v", reply.Failed)
	}
}

func TestProxyBatchCreateAndDelete(t *testing.T) {
	proxies := &fakeProxies{}
	s := connectBatch(t, &fakeInstances{}, proxies)
	r, err := run(t, s, "proxy_batch_create", map[string]any{"nodes": []string{"n1", "used"}})
	if failedCall(r, err) {
		t.Fatalf("batch create: %v %+v", err, r)
	}
	body := firstText(t, r)
	if !strings.Contains(body, `"p-n1"`) || !strings.Contains(body, `"node_id": "used"`) {
		t.Fatalf("reply %s", body)
	}
	if r, err := run(t, s, "proxy_batch_create", map[string]any{"nodes": []string{}}); !failedCall(r, err) {
		t.Fatal("accepted no nodes")
	}
	if r, err := run(t, s, "proxy_batch_delete", map[string]any{"proxies": []string{"tokyo"}, "confirm_names": []string{"tokyo"}}); !failedCall(r, err) {
		t.Fatal("accepted a confirm name with the wrong case")
	}
	if r, err := run(t, s, "proxy_batch_delete", map[string]any{"proxies": []string{"nowhere"}, "confirm_names": []string{"nowhere"}}); !failedCall(r, err) {
		t.Fatal("accepted an unknown proxy")
	}
	if len(proxies.deleted) != 0 {
		t.Fatalf("deleted before confirmation: %v", proxies.deleted)
	}
	r, err = run(t, s, "proxy_batch_delete", map[string]any{"proxies": []string{"tokyo", "0000000a"}, "confirm_names": []string{"Tokyo"}})
	if failedCall(r, err) {
		t.Fatalf("batch delete: %v %+v", err, r)
	}
	if strings.Join(proxies.deleted, ",") != "0000000a" {
		t.Fatalf("deleted %v", proxies.deleted)
	}
}

func TestInstanceBatchLifecycleAndProxy(t *testing.T) {
	fake := &batchInstances{
		fakeInstances: &fakeInstances{list: []instances.Instance{{ID: "aa11", Name: "one"}, {ID: "bb22", Name: "two"}}},
		running:       map[string]bool{"aa11": true, "bb22": true},
	}
	s := connectBatch(t, fake, nil)
	for _, tool := range []string{"instance_batch_start", "instance_batch_stop", "instance_batch_restart"} {
		r, err := run(t, s, tool, map[string]any{"instances": []string{"one", "bb22"}})
		if failedCall(r, err) {
			t.Fatalf("%s: %v %+v", tool, err, r)
		}
		var reply struct {
			Completed []map[string]string `json:"completed"`
			Failed    []any               `json:"failed"`
		}
		if err := json.Unmarshal([]byte(firstText(t, r)), &reply); err != nil {
			t.Fatal(err)
		}
		if len(reply.Completed) != 2 || len(reply.Failed) != 0 {
			t.Fatalf("%s reply %+v", tool, reply)
		}
	}
	if !slices.Contains(fake.started, "aa11") || !slices.Contains(fake.started, "restart:bb22") {
		t.Fatalf("start/restart calls %v", fake.started)
	}
	if !slices.Contains(fake.stopped, "aa11") || !slices.Contains(fake.stopped, "bb22") {
		t.Fatalf("stop calls %v", fake.stopped)
	}
	r, err := run(t, s, "instance_batch_set_proxy", map[string]any{"instances": []string{"one", "two"}, "proxy": "tokyo"})
	if failedCall(r, err) {
		t.Fatalf("batch set proxy: %v %+v", err, r)
	}
	var reply struct {
		Updated []instances.Instance `json:"updated"`
		Failed  []any                `json:"failed"`
	}
	if err := json.Unmarshal([]byte(firstText(t, r)), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Updated) != 2 || len(reply.Failed) != 0 {
		t.Fatalf("set proxy reply %+v", reply)
	}
}
