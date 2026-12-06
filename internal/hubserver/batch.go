package hubserver

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/instances"
)

type BatchInstanceOperation struct {
	Instance    string `json:"instance"`
	OperationID string `json:"operation_id"`
}

// BatchInstanceFailure is one instance of a batch that could not be created.
// The others are still created.
type BatchInstanceFailure struct {
	Proxy string `json:"proxy"`
	Name  string `json:"name,omitempty"`
	Error string `json:"error"`
}

// InstanceBatchCreator is what batch creation needs from the instance manager.
type InstanceBatchCreator interface {
	Registered() ([]instances.Instance, error)
	Create(name, proxy string) (instances.Instance, error)
}

func (s *Server) batchCreateInstances(in instanceRequest) ([]instances.Instance, []BatchInstanceFailure, error) {
	base := ""
	if strings.TrimSpace(in.Base) != "" {
		dir, err := s.baseRevisionDir(in.Base)
		if err != nil {
			return nil, nil, err
		}
		base = dir
	}
	return BatchCreateInstancesFrom(s.Instances, in.Proxies, in.Count, in.Prefix, base)
}

// BatchCreateInstances creates count instances (default 1) per selected proxy.
// Names are generated from prefix-01 upward and never collide with an
// existing instance or with another instance in the same batch. The Hub page
// and MCP both use it.
func BatchCreateInstances(m InstanceBatchCreator, selected []string, count int, prefix string) ([]instances.Instance, []BatchInstanceFailure, error) {
	return BatchCreateInstancesFrom(m, selected, count, prefix, "")
}

// BatchCreateInstancesFrom is BatchCreateInstances with an optional pinned
// base template version.
func BatchCreateInstancesFrom(m InstanceBatchCreator, selected []string, count int, prefix, base string) ([]instances.Instance, []BatchInstanceFailure, error) {
	proxies := make([]string, 0, len(selected))
	seenProxy := map[string]bool{}
	for _, proxy := range selected {
		proxy = strings.TrimSpace(proxy)
		if proxy != "" && !seenProxy[proxy] {
			seenProxy[proxy] = true
			proxies = append(proxies, proxy)
		}
	}
	if len(proxies) == 0 {
		return nil, nil, fmt.Errorf("请选择至少一个代理")
	}
	if count == 0 {
		count = 1
	}
	if count < 1 || count > 20 {
		return nil, nil, fmt.Errorf("每个代理的实例数需为 1 到 20")
	}
	if len(proxies)*count > 200 {
		return nil, nil, fmt.Errorf("一次最多创建 200 个实例")
	}
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "cage"
	}
	existing, err := m.Registered()
	if err != nil {
		return nil, nil, err
	}
	taken := map[string]bool{}
	pattern := regexp.MustCompile(`(?i)^` + regexp.QuoteMeta(prefix) + `-([0-9]+)$`)
	next := 1
	for _, inst := range existing {
		taken[strings.ToLower(inst.Name)] = true
		if match := pattern.FindStringSubmatch(inst.Name); match != nil {
			if n, err := strconv.Atoi(match[1]); err == nil && n >= next {
				next = n + 1
			}
		}
	}
	name := func() string {
		for {
			candidate := fmt.Sprintf("%s-%02d", prefix, next)
			next++
			if !taken[strings.ToLower(candidate)] {
				taken[strings.ToLower(candidate)] = true
				return candidate
			}
		}
	}
	created := []instances.Instance{}
	failed := []BatchInstanceFailure{}
	from, canPinBase := m.(interface {
		CreateFrom(name, proxy, base string) (instances.Instance, error)
	})
	if base != "" && !canPinBase {
		return nil, nil, fmt.Errorf("此实例管理器不支持指定模板版本")
	}
	for _, proxy := range proxies {
		for i := 0; i < count; i++ {
			candidate := name()
			var (
				inst instances.Instance
				err  error
			)
			if base != "" {
				inst, err = from.CreateFrom(candidate, proxy, base)
			} else {
				inst, err = m.Create(candidate, proxy)
			}
			if err != nil {
				failed = append(failed, BatchInstanceFailure{Proxy: proxy, Name: candidate, Error: err.Error()})
				continue
			}
			created = append(created, inst)
		}
	}
	return created, failed, nil
}

func cleanInstanceSelectors(in instanceRequest) ([]string, error) {
	raw := in.Instances
	if len(raw) == 0 && in.Instance != "" {
		raw = []string{in.Instance}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, selector := range raw {
		selector = strings.TrimSpace(selector)
		if selector != "" && !seen[selector] {
			seen[selector] = true
			out = append(out, selector)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("请选择至少一个实例")
	}
	if len(out) > 200 {
		return nil, fmt.Errorf("一次最多处理 200 个实例")
	}
	return out, nil
}

// resolveBatchSelectors cleans the requested selectors and turns "group:<name>"
// and "tag:<name>" into the instances they name. An unknown group or tag is
// reported as a failure instead of ending the whole request.
func (s *Server) resolveBatchSelectors(in instanceRequest) ([]string, []BatchInstanceFailure, error) {
	selectors, err := cleanInstanceSelectors(in)
	if err != nil {
		return nil, nil, err
	}
	out := make([]string, 0, len(selectors))
	failed := []BatchInstanceFailure{}
	seen := map[string]bool{}
	add := func(id string) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, selector := range selectors {
		if !strings.HasPrefix(selector, "group:") && !strings.HasPrefix(selector, "tag:") {
			add(selector)
			continue
		}
		list, selectErr := s.Instances.Select(selector)
		if selectErr != nil {
			failed = append(failed, BatchInstanceFailure{Name: selector, Error: selectErr.Error()})
			continue
		}
		for _, inst := range list {
			add(inst.ID)
		}
	}
	if len(out) > 200 {
		return nil, nil, fmt.Errorf("一次最多处理 200 个实例")
	}
	return out, failed, nil
}

func (s *Server) batchInstanceOperations(in instanceRequest) ([]BatchInstanceOperation, []BatchInstanceFailure, error) {
	selectors, failed, err := s.resolveBatchSelectors(in)
	if err != nil {
		return nil, nil, err
	}
	action := strings.TrimPrefix(in.Action, "batch-")
	operations := []BatchInstanceOperation{}
	for _, selector := range selectors {
		inst, op, runErr := s.startInstanceAction(instanceRequest{Action: action, Instance: selector})
		if runErr != nil {
			failed = append(failed, BatchInstanceFailure{Name: selector, Error: runErr.Error()})
			continue
		}
		operations = append(operations, BatchInstanceOperation{Instance: inst.ID, OperationID: op.ID})
	}
	return operations, failed, nil
}

func (s *Server) batchSetProxy(ctx context.Context, in instanceRequest) ([]instances.Instance, []BatchInstanceFailure, error) {
	if strings.TrimSpace(in.Proxy) == "" {
		return nil, nil, fmt.Errorf("请选择目标代理")
	}
	selectors, failed, err := s.resolveBatchSelectors(in)
	if err != nil {
		return nil, nil, err
	}
	updated := []instances.Instance{}
	for _, selector := range selectors {
		inst, setErr := s.Instances.SetProxy(ctx, selector, in.Proxy)
		if setErr != nil {
			failed = append(failed, BatchInstanceFailure{Proxy: in.Proxy, Name: selector, Error: setErr.Error()})
			continue
		}
		updated = append(updated, inst)
	}
	return updated, failed, nil
}

// batchSetLabels puts every selected instance in one group or gives them all
// the same tags.
func (s *Server) batchSetLabels(in instanceRequest) ([]instances.Instance, []BatchInstanceFailure, error) {
	selectors, failed, err := s.resolveBatchSelectors(in)
	if err != nil {
		return nil, nil, err
	}
	updated := []instances.Instance{}
	for _, selector := range selectors {
		var inst instances.Instance
		var setErr error
		if in.Action == "batch-set-group" {
			inst, setErr = s.Instances.SetGroup(selector, in.Group)
		} else {
			inst, setErr = s.Instances.SetTags(selector, in.Tags)
		}
		if setErr != nil {
			failed = append(failed, BatchInstanceFailure{Name: selector, Error: setErr.Error()})
			continue
		}
		updated = append(updated, inst)
	}
	return updated, failed, nil
}
