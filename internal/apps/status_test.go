package apps

import (
	"context"
	"testing"
	"time"
)

func TestStatusIsShownWhileRunningAndClearedAfter(t *testing.T) {
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => { cage.status("等待人机认证"); await cage.sleep(1500); return 1; });`
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), script))
	installAndGrant(t, e)
	r, err := e.StartRun("demo", "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	seen := ""
	for time.Now().Before(deadline) && seen == "" {
		d, _ := e.Get(r.ID, 0)
		seen = d.Status
		time.Sleep(50 * time.Millisecond)
	}
	if seen != "等待人机认证" {
		t.Fatalf("status while running %q", seen)
	}
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	done, err := e.Wait(ctx, r.ID, nil)
	if err != nil || done.State != StateSucceeded || done.Status != "" {
		t.Fatalf("after: %s %q %v", done.State, done.Status, err)
	}
}
