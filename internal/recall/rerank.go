package recall

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/forge/forge/internal/db"
)

// RerankCandidates is how many principles a rerank reads. On 60 reworded gold
// queries an LLM over the top 30 lifted top-1 from 20 to 50 and recall@10 from 42
// to 51, at about 3 s a query, so it is opt-in and never runs in the hook.
const RerankCandidates = 30

// Rerank reorders the principle results with a completion model, then keeps the
// best limit of them. Other kinds follow unchanged. On any failure it returns the
// original response and the error, so the caller can still show those results.
func Rerank(resp Response, query string, limit int, complete func(prompt string) (string, error)) (Response, error) {
	var principles, others []Result
	for _, r := range resp.Results {
		if r.Kind == db.RecallKindPrinciple {
			principles = append(principles, r)
		} else {
			others = append(others, r)
		}
	}
	if len(principles) < 2 {
		return resp, nil
	}
	if len(principles) > RerankCandidates {
		principles = principles[:RerankCandidates]
	}
	reply, err := complete(rerankPrompt(query, principles))
	if err != nil {
		return resp, fmt.Errorf("rerank: %w", err)
	}
	order, err := parseRerankReply(reply, len(principles))
	if err != nil {
		return resp, fmt.Errorf("rerank: %w", err)
	}
	picked := make([]bool, len(principles))
	ranked := make([]Result, 0, len(principles))
	for _, n := range order {
		if !picked[n-1] {
			picked[n-1] = true
			ranked = append(ranked, principles[n-1])
		}
	}
	for i, r := range principles {
		if !picked[i] {
			ranked = append(ranked, r)
		}
	}
	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	// The search ran deeper than limit; give the other kinds their usual share again.
	perKind := map[string]int{}
	for _, r := range others {
		if perKind[r.Kind]++; limit <= 0 || perKind[r.Kind] <= (limit+1)/2 {
			ranked = append(ranked, r)
		}
	}
	resp.Results = ranked
	return resp, nil
}

func rerankPrompt(query string, principles []Result) string {
	var b strings.Builder
	for i, p := range principles {
		text := p.Title
		if body := strings.TrimSpace(p.Body); body != "" && !p.Partial {
			if len(body) > 300 {
				body = body[:300]
			}
			text += " - " + body
		}
		fmt.Fprintf(&b, "%d. %s\n", i+1, text)
	}
	return fmt.Sprintf("A developer asks: %q\n\nBelow are remembered lessons. Pick the ones most likely to be what they are looking for, best first. Reply with only a JSON array of the numbers of the best 10, e.g. [4,1,7].\n\n%s", query, b.String())
}

func parseRerankReply(reply string, n int) ([]int, error) {
	i, j := strings.Index(reply, "["), strings.LastIndex(reply, "]")
	if i < 0 || j <= i {
		return nil, errors.New("reply has no JSON array")
	}
	var nums []int
	if err := json.Unmarshal([]byte(reply[i:j+1]), &nums); err != nil {
		return nil, fmt.Errorf("reply is not a list of numbers: %w", err)
	}
	var out []int
	for _, v := range nums {
		if v >= 1 && v <= n {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("reply names no listed lesson")
	}
	return out, nil
}

// TrimPrinciples cuts the principle results to limit after a deeper search.
func TrimPrinciples(resp Response, limit int) Response {
	var out []Result
	n := 0
	for _, r := range resp.Results {
		if r.Kind == db.RecallKindPrinciple {
			if n++; n > limit {
				continue
			}
		}
		out = append(out, r)
	}
	resp.Results = out
	return resp
}
