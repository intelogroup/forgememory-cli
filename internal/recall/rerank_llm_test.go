package recall

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/forge/forge/internal/distill"
)

// TestLLMRerankOnGold reranks the dumped top-30 candidates with forge's configured
// completion provider and prints rank counts. Set FORGE_RERANK_CANDS to the file
// FORGE_RECALL_EVAL_DUMP wrote. It uses forge's own config for the key.
func TestLLMRerankOnGold(t *testing.T) {
	path := os.Getenv("FORGE_RERANK_CANDS")
	if path == "" {
		t.Skip("set FORGE_RERANK_CANDS")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var qs []struct {
		Query   string                                  `json:"query"`
		Targets []string                                `json:"targets"`
		Cands   []struct{ ID, Title, Narrative string } `json:"cands"`
	}
	if err := json.Unmarshal(raw, &qs); err != nil {
		t.Fatal(err)
	}
	cfg := distill.LoadConfig()
	t.Logf("provider %s model %s key set: %v", cfg.Provider, cfg.Model, cfg.APIKey != "")
	type tally struct{ top1, at5, at10 int }
	var base, llm tally
	var times []time.Duration
	rank := func(ids []string, tg map[string]bool) int {
		for i, id := range ids {
			if tg[id] {
				return i + 1
			}
		}
		return 0
	}
	add := func(tl *tally, r int) {
		if r == 1 {
			tl.top1++
		}
		if r > 0 && r <= 5 {
			tl.at5++
		}
		if r > 0 && r <= 10 {
			tl.at10++
		}
	}
	fails := 0
	for _, q := range qs {
		var b strings.Builder
		var ids []string
		for i, c := range q.Cands {
			ids = append(ids, c.ID)
			text := c.Title
			if n := strings.TrimSpace(c.Narrative); n != "" && !strings.HasPrefix(n, "Narrative") {
				if len(n) > 300 {
					n = n[:300]
				}
				text += " - " + n
			}
			fmt.Fprintf(&b, "%d. %s\n", i+1, text)
		}
		prompt := fmt.Sprintf("A developer asks: %q\n\nBelow are remembered lessons. Pick the ones most likely to be what they are looking for, best first. Reply with only a JSON array of the numbers of the best 10, e.g. [4,1,7].\n\n%s", q.Query, b.String())
		start := time.Now()
		out, err := distill.CompletePrompt(cfg, prompt)
		times = append(times, time.Since(start))
		tg := map[string]bool{}
		for _, id := range q.Targets {
			tg[id] = true
		}
		order := []string{}
		seen := map[string]bool{}
		var nums []int
		if err == nil {
			if i, j := strings.Index(out, "["), strings.LastIndex(out, "]"); i >= 0 && j > i {
				_ = json.Unmarshal([]byte(out[i:j+1]), &nums)
			}
		}
		if len(nums) == 0 {
			fails++
		}
		for _, n := range nums {
			if n >= 1 && n <= len(ids) && !seen[ids[n-1]] {
				seen[ids[n-1]] = true
				order = append(order, ids[n-1])
			}
		}
		for _, id := range ids {
			if !seen[id] {
				order = append(order, id)
			}
		}
		add(&base, rank(ids, tg))
		add(&llm, rank(order, tg))
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	t.Logf("base   top1 %d <=5 %d <=10 %d", base.top1, base.at5, base.at10)
	t.Logf("llm    top1 %d <=5 %d <=10 %d (unparsed replies: %d)", llm.top1, llm.at5, llm.at10, fails)
	t.Logf("median %v p95 %v of %d queries", times[len(times)/2], times[len(times)*95/100], len(qs))
}
