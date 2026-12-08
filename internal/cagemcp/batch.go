package cagemcp

// Batch tools mirror the Hub's batch actions: instance batch-create and
// proxy batch-create/batch-delete call the same production functions, and
// instance batch delete follows the same stopped-only policy as the Hub.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

type instanceBatchCreateInput struct {
	instances.SettingsSpec
	Proxies   []string `json:"proxies" jsonschema:"proxy ids or names from proxy_status; each gets count new instances"`
	Count     int      `json:"count,omitempty" jsonschema:"instances per proxy, 1-20, default 1; at most 200 in total"`
	Prefix    string   `json:"prefix,omitempty" jsonschema:"name prefix, default cage; names continue from prefix-01 and never collide"`
	Base      string   `json:"base,omitempty" jsonschema:"base template revision; omit to use the current default"`
	Group     string   `json:"group,omitempty" jsonschema:"optional group name assigned to all created instances"`
	Tags      []string `json:"tags,omitempty" jsonschema:"optional tags assigned to all created instances"`
	RequestID string   `json:"request_id,omitempty" jsonschema:"stable idempotency key to recover the same result on a retry"`
}

type instanceBatchDeleteInput struct {
	Instances    []string `json:"instances" jsonschema:"instance ids, names, unique id prefixes, \"group:<name>\" or \"tag:<name>\""`
	ConfirmNames []string `json:"confirm_names" jsonschema:"the exact names of every selected instance, in any order; deleting removes their virtual disks and logins for good"`
}

type proxyBatchCreateInput struct {
	Nodes  []string `json:"nodes" jsonschema:"node ids from proxy_nodes; each node without a proxy becomes one single-node proxy"`
	Prefix string   `json:"prefix,omitempty" jsonschema:"proxy name; empty uses each node's name. Duplicates get \" 2\", \" 3\"…"`
}

type proxyBatchDeleteInput struct {
	Proxies      []string `json:"proxies" jsonschema:"proxy ids or names"`
	ConfirmNames []string `json:"confirm_names" jsonschema:"the exact names of every selected proxy, in any order"`
}

type instanceBatchOperationInput struct {
	Instances []string `json:"instances" jsonschema:"instance ids, names, unique id prefixes, \"group:<name>\" or \"tag:<name>\""`
}

type instanceBatchSetProxyInput struct {
	Instances []string `json:"instances" jsonschema:"instance ids, names, unique id prefixes, \"group:<name>\" or \"tag:<name>\""`
	Proxy     string   `json:"proxy" jsonschema:"target proxy id or name; every selected instance must be stopped"`
}

type batchDeleted struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type batchDeleteFailure struct {
	Instance string `json:"instance"`
	Name     string `json:"name,omitempty"`
	Error    string `json:"error"`
}

// sameNames reports whether confirm holds exactly the names, ignoring order.
func sameNames(names, confirm []string) bool {
	a, b := slices.Clone(names), slices.Clone(confirm)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// expandInstanceSelectors turns "group:<name>" and "tag:<name>" into the
// instance ids they name; every other selector is kept as it is.
func (s *Server) expandInstanceSelectors(selectors []string) ([]string, error) {
	out := make([]string, 0, len(selectors))
	seen := map[string]bool{}
	for _, selector := range selectors {
		selector = strings.TrimSpace(selector)
		if selector == "" {
			continue
		}
		if !strings.HasPrefix(selector, "group:") && !strings.HasPrefix(selector, "tag:") {
			if !seen[selector] {
				seen[selector] = true
				out = append(out, selector)
			}
			continue
		}
		list, err := s.Instances.Select(selector)
		if err != nil {
			return nil, err
		}
		for _, inst := range list {
			if !seen[inst.ID] {
				seen[inst.ID] = true
				out = append(out, inst.ID)
			}
		}
	}
	return out, nil
}

func (s *Server) registerInstanceBatchTools(server *mcp.Server) {
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name: "instance_batch_create",
		Description: "Create count empty instances for each selected proxy, the same as the Hub's batch create. " +
			"Names are generated as prefix-01, prefix-02… Returns created instances and per-instance failures; one failure does not stop the others.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in instanceBatchCreateInput) (*mcp.CallToolResult, any, error) {
		var created []instances.Instance
		var failed []hubserver.BatchInstanceFailure
		var err error
		if s.UseHubCommands {
			created, failed, err = hubserver.CreatePlatformBatchWithLabels(ctx, s.Root, in.Proxies, in.Count, in.Prefix, in.Base, in.RequestID, in.SettingsSpec, in.Group, in.Tags)
		} else if in.Base != "" {
			return nil, nil, errors.New("selecting a template revision requires a Hub")
		} else if in.Features != nil || in.Resources != nil {
			created, failed, err = hubserver.BatchCreateInstancesFrom(s.Instances, in.Proxies, in.Count, in.Prefix, "", in.SettingsSpec)
		} else {
			created, failed, err = hubserver.BatchCreateInstances(s.Instances, in.Proxies, in.Count, in.Prefix)
		}
		if err != nil {
			return nil, nil, err
		}
		if !s.UseHubCommands {
			group := strings.TrimSpace(in.Group)
			for i := range created {
				if group != "" {
					if updated, setErr := s.Instances.SetGroup(created[i].ID, group); setErr == nil {
						created[i] = updated
					}
				}
				if len(in.Tags) > 0 {
					if updated, setErr := s.Instances.SetTags(created[i].ID, in.Tags); setErr == nil {
						created[i] = updated
					}
				}
			}
		}
		return jsonResult(map[string]any{"created": created, "failed": failed})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "instance_batch_delete",
		Description: "Permanently delete several instances with their virtual disks, logins and settings, the same as the Hub's batch delete: " +
			"running instances are refused; stop them separately. confirm_names must list the exact name of every selected instance. Ask the user first.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in instanceBatchDeleteInput) (*mcp.CallToolResult, any, error) {
		if len(in.Instances) == 0 {
			return nil, nil, errors.New("instances is required: use instance_list to find them")
		}
		selectors, err := s.expandInstanceSelectors(in.Instances)
		if err != nil {
			return nil, nil, err
		}
		var selected []instances.Instance
		var names []string
		seen := map[string]bool{}
		for _, sel := range selectors {
			inst, err := s.resolve(sel)
			if err != nil {
				return nil, nil, fmt.Errorf("%s: %w", sel, err)
			}
			if !seen[inst.ID] {
				seen[inst.ID] = true
				selected = append(selected, inst)
				names = append(names, inst.Name)
			}
		}
		if !sameNames(names, in.ConfirmNames) {
			return nil, nil, fmt.Errorf("confirm_names must list exactly these instance names: %q", names)
		}
		deleted := []batchDeleted{}
		failed := []batchDeleteFailure{}
		for _, inst := range selected {
			if ctx.Err() != nil {
				failed = append(failed, batchDeleteFailure{Instance: inst.ID, Name: inst.Name, Error: ctx.Err().Error()})
				continue
			}
			var deleteErr error
			if s.UseHubCommands {
				_, deleteErr = s.executeCommand(ctx, hubserver.Command{Action: "delete", Instance: inst.ID})
			} else {
				finish := s.beginRecord("delete", inst)
				deleteErr = s.Instances.Delete(ctx, inst.ID)
				endRecord(finish, deleteErr, "")
			}
			if deleteErr != nil {
				failed = append(failed, batchDeleteFailure{Instance: inst.ID, Name: inst.Name, Error: deleteErr.Error()})
				continue
			}
			deleted = append(deleted, batchDeleted{ID: inst.ID, Name: inst.Name})
		}
		return jsonResult(map[string]any{"deleted": deleted, "failed": failed})
	})
	for _, action := range []struct {
		name, kind, description string
		run                     func(context.Context, string, io.Writer, io.Writer) error
	}{
		{"instance_batch_start", "start", "Start several instances, waiting for each environment to become ready. A failure does not stop the others.", func(ctx context.Context, sel string, out, errOut io.Writer) error {
			return s.Instances.Start(ctx, sel, out, errOut)
		}},
		{"instance_batch_stop", "stop", "Stop several instances. A failure does not stop the others.", func(ctx context.Context, sel string, out, errOut io.Writer) error {
			return s.Instances.Stop(ctx, sel, out, errOut)
		}},
		{"instance_batch_restart", "restart", "Restart several instances. A failure does not stop the others.", func(ctx context.Context, sel string, out, errOut io.Writer) error {
			return s.Instances.Restart(ctx, sel, out, errOut)
		}},
	} {
		action := action
		mcp.AddTool(server, &mcp.Tool{Name: action.name, Description: action.description},
			func(ctx context.Context, _ *mcp.CallToolRequest, in instanceBatchOperationInput) (*mcp.CallToolResult, any, error) {
				if len(in.Instances) == 0 {
					return nil, nil, errors.New("instances is required: use instance_list to find them")
				}
				selectors, err := s.expandInstanceSelectors(in.Instances)
				if err != nil {
					return nil, nil, err
				}
				completed := []map[string]string{}
				failed := []batchDeleteFailure{}
				for _, selector := range selectors {
					inst, err := s.resolve(selector)
					if err != nil {
						failed = append(failed, batchDeleteFailure{Instance: selector, Error: err.Error()})
						continue
					}
					var output strings.Builder
					var runErr error
					if s.UseHubCommands {
						_, runErr = s.executeCommand(ctx, hubserver.Command{Action: action.kind, Instance: inst.ID})
					} else {
						finish := s.beginRecord(action.kind, inst)
						runErr = action.run(ctx, inst.ID, &output, &output)
						endRecord(finish, runErr, output.String())
					}
					if runErr != nil {
						failed = append(failed, batchDeleteFailure{Instance: inst.ID, Name: inst.Name, Error: fmt.Sprintf("%v\n%s", runErr, tail(output.String(), 500))})
						continue
					}
					completed = append(completed, map[string]string{"instance": inst.ID, "name": inst.Name})
				}
				return jsonResult(map[string]any{"completed": completed, "failed": failed})
			})
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "instance_batch_set_proxy",
		Description: "Bind several stopped instances to one proxy. A running or otherwise invalid instance is reported individually; the others still change.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in instanceBatchSetProxyInput) (*mcp.CallToolResult, any, error) {
		if len(in.Instances) == 0 || strings.TrimSpace(in.Proxy) == "" {
			return nil, nil, errors.New("instances and proxy are required")
		}
		selectors, err := s.expandInstanceSelectors(in.Instances)
		if err != nil {
			return nil, nil, err
		}
		updated := []instances.Instance{}
		failed := []batchDeleteFailure{}
		for _, selector := range selectors {
			inst, err := s.Instances.SetProxy(ctx, selector, in.Proxy)
			if err != nil {
				failed = append(failed, batchDeleteFailure{Instance: selector, Error: err.Error()})
				continue
			}
			updated = append(updated, inst)
		}
		return jsonResult(map[string]any{"updated": updated, "failed": failed})
	})
}

func (s *Server) registerProxyBatchTools(server *mcp.Server) {
	destructive := true
	mcp.AddTool(server, &mcp.Tool{
		Name: "proxy_batch_create",
		Description: "Create one single-node proxy for each selected node that has no proxy yet, in one change and one core reload, the same as the Hub's batch create. " +
			"Returns created proxies and per-node failures.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in proxyBatchCreateInput) (*mcp.CallToolResult, any, error) {
		created, failed, err := s.Proxies.CreateNodes(ctx, in.Nodes, in.Prefix)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"created": created, "failed": failed})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "proxy_batch_delete",
		Description: "Close several proxies' ports in one change, the same as the Hub's batch delete. A proxy bound to an instance is refused individually; the others still go. " +
			"confirm_names must list the exact name of every selected proxy.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in proxyBatchDeleteInput) (*mcp.CallToolResult, any, error) {
		if len(in.Proxies) == 0 {
			return nil, nil, errors.New("proxies is required: use proxy_status to find them")
		}
		st, err := s.Proxies.Status(ctx)
		if err != nil {
			return nil, nil, err
		}
		var ids, names []string
		seen := map[string]bool{}
		for _, sel := range in.Proxies {
			found := false
			for _, p := range st.Proxies {
				if p.ID == sel || strings.EqualFold(p.Name, sel) {
					found = true
					if !seen[p.ID] {
						seen[p.ID] = true
						ids = append(ids, p.ID)
						names = append(names, p.Name)
					}
					break
				}
			}
			if !found {
				return nil, nil, fmt.Errorf("no such proxy: %s", sel)
			}
		}
		if !sameNames(names, in.ConfirmNames) {
			return nil, nil, fmt.Errorf("confirm_names must list exactly these proxy names: %q", names)
		}
		deleted, failed, err := s.Proxies.DeleteMany(ctx, ids)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"deleted": deleted, "failed": failed})
	})
}
