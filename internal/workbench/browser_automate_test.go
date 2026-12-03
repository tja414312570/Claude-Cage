package workbench

import (
	"strings"
	"testing"
)

func TestValidBrowserAutomation(t *testing.T) {
	good := []browserInput{
		{Op: "snapshot"}, {Op: "screenshot"}, {Op: "click", X: 5, Y: 6}, {Op: "click", X: 5, Y: 6, ClickCount: 2},
		{Op: "type", Text: "hello"}, {Op: "key", Key: "Enter"}, {Op: "key", Key: "a", Modifiers: []string{"ctrl"}},
		{Op: "scroll", DeltaY: -300},
	}
	for _, input := range good {
		if err := validBrowserAutomation(&input); err != nil {
			t.Errorf("%+v rejected: %v", input, err)
		}
	}
	bad := []browserInput{
		{}, {Op: "evaluate"}, {Op: "click", X: -1}, {Op: "click", X: 1, ClickCount: 3}, {Op: "type"},
		{Op: "type", Text: strings.Repeat("x", 8193)}, {Op: "key"}, {Op: "scroll"}, {Op: "scroll", DeltaY: 9000},
	}
	for _, input := range bad {
		if err := validBrowserAutomation(&input); err == nil {
			t.Errorf("%+v accepted", input)
		}
	}
}
