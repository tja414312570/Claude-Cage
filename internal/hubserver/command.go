package hubserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/operations"
)

// Command is the common lifecycle request used by Hub, CLI, MCP and jobs.
// RequestID may be reused by a caller that has not received the first receipt.
type Command struct {
	Instance  string
	Action    string
	Name      string
	Proxy     string
	Source    string
	RequestID string
	Progress  func(operations.Operation)
}

func platformClient(ctx context.Context, root, exe string) (*HubClient, error) {
	client, err := OpenHub(ctx, root)
	if err == nil {
		return client, nil
	}
	if _, err = EntryURL(ctx, root, exe); err != nil {
		return nil, err
	}
	return OpenHub(ctx, root)
}

// CreatePlatformInstance applies the same template pointer and configuration
// validation to native, CLI and MCP creations.
func CreatePlatformInstance(ctx context.Context, root, name, proxy, base, requestID string, spec instances.SettingsSpec) (instances.Instance, error) {
	return CreatePlatformInstanceWithLabels(ctx, root, name, proxy, base, requestID, spec, "", nil)
}

// CreatePlatformInstanceWithLabels creates an instance via the Hub and optionally
// assigns its initial group and tags.
func CreatePlatformInstanceWithLabels(ctx context.Context, root, name, proxy, base, requestID string, spec instances.SettingsSpec, group string, tags []string) (instances.Instance, error) {
	var inst instances.Instance
	client, err := platformClient(ctx, root, "")
	if err != nil {
		return inst, err
	}
	if requestID == "" {
		requestID, err = operations.NewID()
		if err != nil {
			return inst, err
		}
	}
	err = client.Do(ctx, http.MethodPost, "/api/instances", instanceRequest{
		Action:       "create",
		RequestID:    requestID,
		Name:         name,
		Proxy:        proxy,
		Base:         base,
		SettingsSpec: spec,
		Group:        group,
		Tags:         tags,
	}, &inst)
	return inst, err
}

// CreatePlatformBatch applies the same template and configuration to every
// instance through the Hub's batch route.
func CreatePlatformBatch(ctx context.Context, root string, proxies []string, count int, prefix, base, requestID string, spec instances.SettingsSpec) ([]instances.Instance, []BatchInstanceFailure, error) {
	return CreatePlatformBatchWithLabels(ctx, root, proxies, count, prefix, base, requestID, spec, "", nil)
}

// CreatePlatformBatchWithLabels creates a batch of instances via the Hub and
// optionally assigns their initial group and tags.
func CreatePlatformBatchWithLabels(ctx context.Context, root string, proxies []string, count int, prefix, base, requestID string, spec instances.SettingsSpec, group string, tags []string) ([]instances.Instance, []BatchInstanceFailure, error) {
	client, err := platformClient(ctx, root, "")
	if err != nil {
		return nil, nil, err
	}
	var result struct {
		Created []instances.Instance   `json:"created"`
		Failed  []BatchInstanceFailure `json:"failed"`
	}
	if requestID == "" {
		requestID, err = operations.NewID()
		if err != nil {
			return nil, nil, err
		}
	}
	input := instanceRequest{
		Action:       "batch-create",
		RequestID:    requestID,
		Proxies:      proxies,
		Count:        count,
		Prefix:       prefix,
		Base:         base,
		SettingsSpec: spec,
		Group:        group,
		Tags:         tags,
	}
	err = client.Do(ctx, http.MethodPost, "/api/instances", input, &result)
	return result.Created, result.Failed, err
}

// ExecuteCommand submits to the platform's single writer, then observes its
// receipt. Cancelling the caller's wait does not cancel the accepted command.
func ExecuteCommand(ctx context.Context, root, exe string, command Command) (operations.Operation, error) {
	if command.RequestID == "" {
		var err error
		command.RequestID, err = operations.NewID()
		if err != nil {
			return operations.Operation{}, err
		}
	}
	client, err := platformClient(ctx, root, exe)
	if err != nil {
		return operations.Operation{}, err
	}
	var receipt struct {
		ID string `json:"operation_id"`
	}
	path := "/api/v1/instances/" + url.PathEscape(command.Instance) + "/actions/" + url.PathEscape(command.Action)
	input := instanceRequest{Name: command.Name, Proxy: command.Proxy, Source: command.Source, RequestID: command.RequestID}
	if err := client.Do(ctx, http.MethodPost, path, input, &receipt); err != nil {
		return operations.Operation{}, fmt.Errorf("请求 %s：%w", command.RequestID, err)
	}
	if receipt.ID == "" {
		return operations.Operation{}, fmt.Errorf("管理中心未返回操作编号（请求 %s）", command.RequestID)
	}
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		var op operations.Operation
		err := client.Do(ctx, http.MethodGet, "/api/v1/operations/"+receipt.ID, nil, &op)
		if err != nil && ctx.Err() == nil && Running(root) {
			if fresh, openErr := OpenHub(ctx, root); openErr == nil {
				client = fresh
				err = client.Do(ctx, http.MethodGet, "/api/v1/operations/"+receipt.ID, nil, &op)
			}
		}
		if err != nil {
			return operations.Operation{}, fmt.Errorf("操作 %s：%w", receipt.ID, err)
		}
		if command.Progress != nil {
			command.Progress(op)
		}
		if !op.Running() {
			if op.State != operations.Succeeded {
				return op, fmt.Errorf("操作 %s：%s", op.ID, op.Error)
			}
			return op, nil
		}
		select {
		case <-ctx.Done():
			return op, fmt.Errorf("已停止等待操作 %s：%w", op.ID, ctx.Err())
		case <-timer.C:
		}
	}
}
