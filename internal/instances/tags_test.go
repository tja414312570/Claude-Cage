package instances

import (
	"strings"
	"testing"
)

func TestTagsAndGroupsAreStoredAndSelected(t *testing.T) {
	m, _ := newManager(t)
	a := create(t, m, "甲")
	b := create(t, m, "乙")
	c := create(t, m, "丙")

	// Tags are trimmed, de-duplicated case-insensitively and ordered.
	got, err := m.SetTags(a.ID, []string{" 东京 ", "prod", "PROD", "", "东京"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Tags, ",") != "prod,东京" {
		t.Fatalf("tags = %v", got.Tags)
	}
	if _, err = m.SetGroup(a.ID, " 日本 "); err != nil {
		t.Fatal(err)
	}
	if _, err = m.SetGroup(b.ID, "日本"); err != nil {
		t.Fatal(err)
	}
	if _, err = m.SetTags(c.ID, []string{"prod"}); err != nil {
		t.Fatal(err)
	}

	// The registry keeps them.
	back, err := m.Resolve(a.ID)
	if err != nil || back.Group != "日本" || strings.Join(back.Tags, ",") != "prod,东京" {
		t.Fatalf("stored instance = %+v %v", back, err)
	}

	// A group and a tag select every instance that has them.
	group, err := m.Select("group:日本")
	if err != nil || len(group) != 2 {
		t.Fatalf("group select = %+v %v", group, err)
	}
	tagged, err := m.Select("tag:prod")
	if err != nil || len(tagged) != 2 {
		t.Fatalf("tag select = %+v %v", tagged, err)
	}
	// An instance selector still selects exactly one.
	one, err := m.Select(b.Name)
	if err != nil || len(one) != 1 || one[0].ID != b.ID {
		t.Fatalf("instance select = %+v %v", one, err)
	}
	// An unknown group or tag is an error, not an empty selection.
	if _, err = m.Select("group:没有"); err == nil {
		t.Fatal("an unknown group was accepted")
	}
	if _, err = m.Select("tag:没有"); err == nil {
		t.Fatal("an unknown tag was accepted")
	}
	if _, err = m.Select("group:"); err == nil {
		t.Fatal("an empty group name was accepted")
	}

	// Clearing works.
	if _, err = m.SetTags(a.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = m.SetGroup(a.ID, ""); err != nil {
		t.Fatal(err)
	}
	cleared, err := m.Resolve(a.ID)
	if err != nil || cleared.Group != "" || len(cleared.Tags) != 0 {
		t.Fatalf("cleared instance = %+v %v", cleared, err)
	}
}

func TestTagsAndGroupsAreChecked(t *testing.T) {
	m, _ := newManager(t)
	a := create(t, m, "甲")

	if _, err := m.SetTags(a.ID, []string{strings.Repeat("x", maxTagRunes+1)}); err == nil {
		t.Fatal("an over-long tag was accepted")
	}
	if _, err := m.SetTags(a.ID, []string{"a\nb"}); err == nil {
		t.Fatal("a control character was accepted")
	}
	many := make([]string, maxTags+1)
	for i := range many {
		many[i] = "t" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if _, err := m.SetTags(a.ID, many); err == nil {
		t.Fatal("more tags than the limit were accepted")
	}
	if _, err := m.SetGroup(a.ID, strings.Repeat("g", maxGroupRunes+1)); err == nil {
		t.Fatal("an over-long group was accepted")
	}
	if _, err := m.SetGroup("没有这个实例", "g"); err == nil {
		t.Fatal("an unknown instance was accepted")
	}
}
