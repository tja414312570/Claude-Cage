package instances

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxTags       = 20
	maxTagRunes   = 32
	maxGroupRunes = 32
)

// cleanTags trims, checks, de-duplicates and orders the tags of one instance.
// An empty list clears them.
func cleanTags(tags []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if n := utf8.RuneCountInString(tag); n > maxTagRunes || !utf8.ValidString(tag) {
			return nil, fmt.Errorf("标签需为 1 到 %d 个字符", maxTagRunes)
		}
		for _, r := range tag {
			if unicode.IsControl(r) {
				return nil, errors.New("标签不能包含控制字符")
			}
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
	}
	if len(out) > maxTags {
		return nil, fmt.Errorf("最多 %d 个标签", maxTags)
	}
	sort.Strings(out)
	return out, nil
}

// cleanGroup checks a group name; an empty name clears the group.
func cleanGroup(group string) (string, error) {
	group = strings.TrimSpace(group)
	if group == "" {
		return "", nil
	}
	if n := utf8.RuneCountInString(group); n > maxGroupRunes || !utf8.ValidString(group) {
		return "", fmt.Errorf("分组需为 1 到 %d 个字符", maxGroupRunes)
	}
	for _, r := range group {
		if unicode.IsControl(r) {
			return "", errors.New("分组不能包含控制字符")
		}
	}
	return group, nil
}

// SetTags replaces the tags of one instance.
func (m *Manager) SetTags(selector string, tags []string) (Instance, error) {
	cleaned, err := cleanTags(tags)
	if err != nil {
		return Instance{}, err
	}
	var updated Instance
	err = m.mutate(func(reg *registry) error {
		inst, err := reg.find(selector)
		if err != nil {
			return err
		}
		for i := range reg.Instances {
			if reg.Instances[i].ID == inst.ID {
				reg.Instances[i].Tags = cleaned
				updated = reg.Instances[i]
			}
		}
		return nil
	})
	return updated, err
}

// SetGroup puts one instance in a group, or takes it out with an empty name.
func (m *Manager) SetGroup(selector, group string) (Instance, error) {
	cleaned, err := cleanGroup(group)
	if err != nil {
		return Instance{}, err
	}
	var updated Instance
	err = m.mutate(func(reg *registry) error {
		inst, err := reg.find(selector)
		if err != nil {
			return err
		}
		for i := range reg.Instances {
			if reg.Instances[i].ID == inst.ID {
				reg.Instances[i].Group = cleaned
				updated = reg.Instances[i]
			}
		}
		return nil
	})
	return updated, err
}

// Select resolves one selector to the instances it names: an instance id,
// name or unique id prefix, "group:<name>" or "tag:<name>".
func (m *Manager) Select(selector string) ([]Instance, error) {
	selector = strings.TrimSpace(selector)
	if _, err := m.EnsureDefault(); err != nil {
		return nil, err
	}
	reg, err := m.loadRegistry()
	if err != nil {
		return nil, err
	}
	kind, value, ok := strings.Cut(selector, ":")
	if !ok || (kind != "group" && kind != "tag") {
		inst, err := reg.find(selector)
		if err != nil {
			return nil, err
		}
		return []Instance{inst}, nil
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("%s: 后面要写名称", kind)
	}
	var out []Instance
	for _, inst := range reg.Instances {
		if kind == "group" {
			if inst.Group != "" && strings.EqualFold(inst.Group, value) {
				out = append(out, inst)
			}
			continue
		}
		for _, tag := range inst.Tags {
			if strings.EqualFold(tag, value) {
				out = append(out, inst)
				break
			}
		}
	}
	if len(out) == 0 {
		if kind == "group" {
			return nil, fmt.Errorf("没有分组“%s”里的实例", value)
		}
		return nil, fmt.Errorf("没有带标签“%s”的实例", value)
	}
	return out, nil
}
