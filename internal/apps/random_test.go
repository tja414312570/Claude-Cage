package apps

import (
	"encoding/json"
	"testing"
)

func TestScriptsGetSecureRandomness(t *testing.T) {
	script := `import { app } from "cage:app";
export default app(async ({ cage }) => {
  const counts = [0, 0, 0];
  for (let i = 0; i < 3000; i++) counts[cage.random.int(3)]++;
  const s = cage.random.string(64, "ab");
  const bytes = cage.random.bytes(16);
  const shuffled = cage.random.shuffle([1, 2, 3, 4, 5]).sort();
  let bad = "";
  try { cage.random.int(0); } catch (e) { bad = e.message; }
  return { counts, s, bytes: bytes.length, inRange: bytes.every(b => b >= 0 && b <= 255), shuffled, bad,
    differ: cage.random.string(16, "abcdefghijklmnopqrstuvwxyz") !== cage.random.string(16, "abcdefghijklmnopqrstuvwxyz") };
});`
	e, _, _ := newTestEngine(t, appFiles(manifest("", "", 60), script))
	installAndGrant(t, e)
	r := runToEnd(t, e, nil)
	if r.State != StateSucceeded {
		t.Fatalf("run %s: %s\n%s", r.State, r.Error, r.Stack)
	}
	var res struct {
		Counts   []int  `json:"counts"`
		S        string `json:"s"`
		Bytes    int    `json:"bytes"`
		InRange  bool   `json:"inRange"`
		Shuffled []int  `json:"shuffled"`
		Bad      string `json:"bad"`
		Differ   bool   `json:"differ"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	for _, c := range res.Counts {
		if c < 850 || c > 1150 {
			t.Fatalf("not uniform: %v", res.Counts)
		}
	}
	for _, ch := range res.S {
		if ch != 'a' && ch != 'b' {
			t.Fatalf("string outside its set: %q", res.S)
		}
	}
	if len(res.S) != 64 || res.Bytes != 16 || !res.InRange || !res.Differ || res.Bad == "" {
		t.Fatalf("result %s", r.Result)
	}
	if len(res.Shuffled) != 5 || res.Shuffled[0] != 1 || res.Shuffled[4] != 5 {
		t.Fatalf("shuffle lost items: %v", res.Shuffled)
	}
}
