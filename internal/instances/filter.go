package instances

import (
	"net/url"
	"strings"
)

// UngroupedFilter matches instances with no assigned group.
const UngroupedFilter = "__ungrouped__"

// Filter narrows an instance inventory across group, tag, exit country, state,
// proxy, and free-text query criteria. Every field is optional; empty fields do
// not restrict results.
type Filter struct {
	Group         string   `json:"group,omitempty"`
	Groups        []string `json:"groups,omitempty"`
	ExcludeGroups []string `json:"exclude_groups,omitempty"`
	Tag           string   `json:"tag,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	Country       string   `json:"country,omitempty"`
	Countries     []string `json:"countries,omitempty"`
	State         string   `json:"state,omitempty"`
	Proxy         string   `json:"proxy,omitempty"`
	Query         string   `json:"query,omitempty"`
}

func appendFilterTokens(dst []string, values ...string) []string {
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				dst = append(dst, trimmed)
			}
		}
	}
	return dst
}

func (f Filter) normalized() Filter {
	var out Filter
	out.Groups = appendFilterTokens(nil, f.Group)
	out.Groups = appendFilterTokens(out.Groups, f.Groups...)
	out.ExcludeGroups = appendFilterTokens(nil, f.ExcludeGroups...)
	out.Tags = appendFilterTokens(nil, f.Tag)
	out.Tags = appendFilterTokens(out.Tags, f.Tags...)
	out.Countries = appendFilterTokens(nil, f.Country)
	out.Countries = appendFilterTokens(out.Countries, f.Countries...)
	for i, c := range out.Countries {
		out.Countries[i] = strings.ToUpper(c)
	}
	out.State = strings.ToLower(strings.TrimSpace(f.State))
	out.Proxy = strings.TrimSpace(f.Proxy)
	out.Query = strings.TrimSpace(f.Query)
	return out
}

// Empty reports whether no filter criteria are active.
func (f Filter) Empty() bool {
	n := f.normalized()
	return len(n.Groups) == 0 &&
		len(n.ExcludeGroups) == 0 &&
		len(n.Tags) == 0 &&
		len(n.Countries) == 0 &&
		n.State == "" &&
		n.Proxy == "" &&
		n.Query == ""
}

func groupTokenMatches(instGroup, token string) bool {
	g := strings.TrimSpace(instGroup)
	if token == UngroupedFilter {
		return g == ""
	}
	return strings.EqualFold(g, token)
}

// Matches reports whether info satisfies every configured filter criterion.
func (f Filter) Matches(info Info, busy bool) bool {
	n := f.normalized()

	if len(n.Groups) > 0 {
		matched := false
		for _, token := range n.Groups {
			if groupTokenMatches(info.Group, token) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	if len(n.ExcludeGroups) > 0 {
		for _, token := range n.ExcludeGroups {
			if groupTokenMatches(info.Group, token) {
				return false
			}
		}
	}

	if len(n.Tags) > 0 {
		matched := false
		for _, wanted := range n.Tags {
			for _, have := range info.Tags {
				if strings.EqualFold(strings.TrimSpace(have), wanted) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}

	if len(n.Countries) > 0 {
		code := strings.ToUpper(strings.TrimSpace(info.ExitCountry))
		matched := false
		for _, wanted := range n.Countries {
			if code != "" && code == wanted {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	switch n.State {
	case "":
	case "running":
		if !info.State.Running() {
			return false
		}
	case "stopped":
		if info.State.Running() {
			return false
		}
	case "service":
		if !info.State.Service {
			return false
		}
	case "busy":
		if !busy {
			return false
		}
	}

	if n.Proxy != "" {
		if !strings.EqualFold(strings.TrimSpace(info.Proxy), n.Proxy) &&
			!strings.EqualFold(strings.TrimSpace(info.ProxyName), n.Proxy) {
			return false
		}
	}

	if n.Query != "" {
		q := strings.ToLower(n.Query)
		fields := []string{
			info.Name,
			info.ID,
			info.Proxy,
			info.ProxyName,
			info.Group,
			info.ExitIP,
			info.ExitCountry,
			info.ExitCountryName,
		}
		matched := false
		for _, field := range fields {
			if field != "" && strings.Contains(strings.ToLower(field), q) {
				matched = true
				break
			}
		}
		if !matched {
			for _, tag := range info.Tags {
				if tag != "" && strings.Contains(strings.ToLower(tag), q) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}

	return true
}

// FilterInfos returns the subset of list matching f.
func FilterInfos(list []Info, f Filter) []Info {
	if f.Empty() {
		return list
	}
	out := make([]Info, 0, len(list))
	for _, info := range list {
		if f.Matches(info, false) {
			out = append(out, info)
		}
	}
	return out
}

// FilterFromQuery parses standard HTTP query parameters into a Filter.
func FilterFromQuery(q url.Values) Filter {
	return Filter{
		Group:         q.Get("group"),
		Groups:        q["groups"],
		ExcludeGroups: q["exclude_groups"],
		Tag:           q.Get("tag"),
		Tags:          q["tags"],
		Country:       q.Get("country"),
		Countries:     q["countries"],
		State:         q.Get("state"),
		Proxy:         q.Get("proxy"),
		Query:         q.Get("query"),
	}
}
