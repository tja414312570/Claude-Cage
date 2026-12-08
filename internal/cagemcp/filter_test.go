package cagemcp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyhub"
)

type labelFakeInstances struct {
	*fakeInstances
	seq int
}

func (l *labelFakeInstances) Create(name, proxy string) (instances.Instance, error) {
	l.seq++
	inst := instances.Instance{ID: fmt.Sprintf("inst-%d", l.seq), Name: name, Proxy: proxy}
	l.list = append(l.list, inst)
	return inst, nil
}

func (l *labelFakeInstances) SetGroup(selector, group string) (instances.Instance, error) {
	for i := range l.list {
		if l.list[i].ID == selector || l.list[i].Name == selector {
			l.list[i].Group = group
			return l.list[i], nil
		}
	}
	return instances.Instance{}, fmt.Errorf("not found: %s", selector)
}

func (l *labelFakeInstances) SetTags(selector string, tags []string) (instances.Instance, error) {
	for i := range l.list {
		if l.list[i].ID == selector || l.list[i].Name == selector {
			l.list[i].Tags = append([]string(nil), tags...)
			return l.list[i], nil
		}
	}
	return instances.Instance{}, fmt.Errorf("not found: %s", selector)
}

func TestMCPInstanceListFiltersAndEnrichesAndCreatesWithLabels(t *testing.T) {
	insts := &labelFakeInstances{
		fakeInstances: &fakeInstances{
			list: []instances.Instance{
				{ID: "id-1", Name: "jp-1", Proxy: "0000000a", Group: "轻量浏览器", Tags: []string{"prod"}},
				{ID: "id-2", Name: "android-1", Proxy: "0000000a", Group: "安卓虚拟机", Tags: []string{"android"}},
				{ID: "id-3", Name: "plain-1", Proxy: "0000000a"},
			},
		},
	}
	session := connectBatch(t, insts, &fakeProxies{})
	ctx := context.Background()

	// 1. instance_list with group filter and exit enrichment check.
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "instance_list",
		Arguments: map[string]any{"group": "轻量浏览器", "country": "jp"},
	})
	if err != nil || res.IsError {
		t.Fatalf("instance_list failed: %v %+v", err, res)
	}
	var listed []instances.Info
	text := res.Content[0].(*mcp.TextContent).Text
	if err := json.Unmarshal([]byte(text), &listed); err != nil {
		t.Fatalf("decode instance_list: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != "id-1" {
		t.Fatalf("listed = %+v, want [id-1]", listed)
	}
	if listed[0].ExitIP != "203.0.113.9" || listed[0].ExitCountry != "JP" {
		t.Fatalf("expected exit metadata on MCP instance_list, got %+v", listed[0])
	}

	// 2. exclude_groups filter.
	resEx, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "instance_list",
		Arguments: map[string]any{"exclude_groups": []string{"安卓虚拟机", "__ungrouped__"}},
	})
	if err != nil || resEx.IsError {
		t.Fatalf("instance_list exclude_groups failed: %v", err)
	}
	listed = nil
	if err := json.Unmarshal([]byte(resEx.Content[0].(*mcp.TextContent).Text), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != "id-1" {
		t.Fatalf("exclude_groups listed = %+v", listed)
	}

	// 3. instance_create with group & tags.
	createdRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "instance_create",
		Arguments: map[string]any{
			"name":  "claude-1",
			"proxy": "0000000a",
			"group": "Claude",
			"tags":  []string{"vip", "jp"},
		},
	})
	if err != nil || createdRes.IsError {
		t.Fatalf("instance_create with labels failed: %v %+v", err, createdRes)
	}
	var created instances.Instance
	if err := json.Unmarshal([]byte(createdRes.Content[0].(*mcp.TextContent).Text), &created); err != nil {
		t.Fatal(err)
	}
	if created.Group != "Claude" || len(created.Tags) != 2 || created.Tags[0] != "vip" {
		t.Fatalf("created labels mismatch: %+v", created)
	}

	// 4. instance_batch_create with group & tags.
	batchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "instance_batch_create",
		Arguments: map[string]any{
			"proxies": []string{"0000000a"},
			"count":   2,
			"prefix":  "sg",
			"group":   "轻量浏览器",
			"tags":    []string{"batch-a"},
		},
	})
	if err != nil || batchRes.IsError {
		t.Fatalf("instance_batch_create with labels failed: %v %+v", err, batchRes)
	}
	var batchOut struct {
		Created []instances.Instance `json:"created"`
	}
	if err := json.Unmarshal([]byte(batchRes.Content[0].(*mcp.TextContent).Text), &batchOut); err != nil {
		t.Fatal(err)
	}
	if len(batchOut.Created) != 2 {
		t.Fatalf("batch created len=%d, want 2", len(batchOut.Created))
	}
	for _, c := range batchOut.Created {
		if c.Group != "轻量浏览器" || len(c.Tags) != 1 || c.Tags[0] != "batch-a" {
			t.Fatalf("batch item labels mismatch: %+v", c)
		}
	}
	_ = proxyhub.ExitInfo{}
}
