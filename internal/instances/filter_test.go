package instances

import (
	"net/url"
	"testing"
)

func TestFilterMatchesAndEmpty(t *testing.T) {
	if !(Filter{}).Empty() {
		t.Fatal("expected zero Filter to be empty")
	}
	list := []Info{
		{
			Instance:        Instance{ID: "i1", Name: "日本-01", Proxy: "p-jp", Group: "轻量浏览器", Tags: []string{"prod", "proton"}},
			ProxyName:       "AWS日本01",
			State:           State{Service: true, VM: true},
			ExitIP:          "18.181.251.213",
			ExitCountry:     "JP",
			ExitCountryName: "Japan",
		},
		{
			Instance:        Instance{ID: "i2", Name: "安卓-01", Proxy: "p-jp", Group: "安卓虚拟机", Tags: []string{"android"}},
			ProxyName:       "AWS日本01",
			State:           State{Service: false, VM: false},
			ExitIP:          "18.181.251.213",
			ExitCountry:     "JP",
			ExitCountryName: "Japan",
		},
		{
			Instance:        Instance{ID: "i3", Name: "新-01", Proxy: "p-sg", Group: "", Tags: []string{"prod", "claude"}},
			ProxyName:       "新加坡01",
			State:           State{Service: true, VM: false},
			ExitIP:          "67.159.48.146",
			ExitCountry:     "SG",
			ExitCountryName: "Singapore",
		},
	}

	if got := FilterInfos(list, Filter{}); len(got) != 3 {
		t.Fatalf("empty filter len=%d, want 3", len(got))
	}
	if got := FilterInfos(list, Filter{Group: "轻量浏览器"}); len(got) != 1 || got[0].ID != "i1" {
		t.Fatalf("group filter got %+v", got)
	}
	if got := FilterInfos(list, Filter{Groups: []string{"__ungrouped__"}}); len(got) != 1 || got[0].ID != "i3" {
		t.Fatalf("ungrouped filter got %+v", got)
	}
	if got := FilterInfos(list, Filter{ExcludeGroups: []string{"安卓虚拟机", "__ungrouped__"}}); len(got) != 1 || got[0].ID != "i1" {
		t.Fatalf("exclude_groups got %+v", got)
	}
	if got := FilterInfos(list, Filter{Country: "sg"}); len(got) != 1 || got[0].ID != "i3" {
		t.Fatalf("country filter got %+v", got)
	}
	if got := FilterInfos(list, Filter{Countries: []string{"JP", "SG"}, Tags: []string{"prod"}}); len(got) != 2 {
		t.Fatalf("countries+tags got %+v", got)
	}
	if got := FilterInfos(list, Filter{State: "running"}); len(got) != 2 {
		t.Fatalf("running state got %d, want 2", len(got))
	}
	if got := FilterInfos(list, Filter{State: "stopped"}); len(got) != 1 || got[0].ID != "i2" {
		t.Fatalf("stopped state got %+v", got)
	}
	if got := FilterInfos(list, Filter{State: "service"}); len(got) != 2 {
		t.Fatalf("service state got %d, want 2", len(got))
	}
	if !(Filter{State: "busy"}).Matches(list[0], true) || (Filter{State: "busy"}).Matches(list[0], false) {
		t.Fatalf("busy filter mismatch")
	}
	if got := FilterInfos(list, Filter{Proxy: "aws日本01", Group: "轻量浏览器"}); len(got) != 1 || got[0].ID != "i1" {
		t.Fatalf("proxy+group got %+v", got)
	}
	if got := FilterInfos(list, Filter{Query: "67.159.48"}); len(got) != 1 || got[0].ID != "i3" {
		t.Fatalf("query IP got %+v", got)
	}
	if got := FilterInfos(list, Filter{Query: "PROTON"}); len(got) != 1 || got[0].ID != "i1" {
		t.Fatalf("query tag got %+v", got)
	}
}

func TestFilterFromQueryParsesRepeatedAndCSV(t *testing.T) {
	q, err := url.ParseQuery("group=%E8%BD%BB%E9%87%8F%E6%B5%8F%E8%A7%88%E5%99%A8&exclude_groups=%E5%AE%89%E5%8D%93,%20Claude&countries=jp,sg&tags=a&tags=b&state=running&proxy=p1&query=tokyo")
	if err != nil {
		t.Fatal(err)
	}
	f := FilterFromQuery(q)
	if f.Empty() {
		t.Fatal("expected parsed filter not empty")
	}
	match := Info{
		Instance:    Instance{ID: "x", Name: "tokyo-1", Proxy: "p1", Group: "轻量浏览器", Tags: []string{"b"}},
		State:       State{VM: true},
		ExitCountry: "SG",
	}
	if !f.Matches(match, false) {
		t.Fatalf("expected match for %+v", f)
	}
	excluded := match
	excluded.Group = "Claude"
	if f.Matches(excluded, false) {
		t.Fatalf("expected Claude to be excluded")
	}
}
