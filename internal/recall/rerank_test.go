package recall

import (
	"errors"
	"strings"
	"testing"

	"github.com/forge/forge/internal/db"
)

func principleResults(titles ...string) Response {
	var r Response
	for i, t := range titles {
		r.Results = append(r.Results, Result{RecallDoc: db.RecallDoc{Kind: db.RecallKindPrinciple, ID: string(rune('a' + i)), Title: t}})
	}
	r.Results = append(r.Results, Result{RecallDoc: db.RecallDoc{Kind: db.RecallKindNote, ID: "n", Title: "note"}})
	return r
}

func ids(r Response) string {
	var s []string
	for _, x := range r.Results {
		s = append(s, x.ID)
	}
	return strings.Join(s, "")
}

func TestRerankReordersTrimsAndKeepsOtherKinds(t *testing.T) {
	resp := principleResults("one", "two", "three", "four")
	var prompt string
	got, err := Rerank(resp, "q", 3, func(p string) (string, error) { prompt = p; return "Best: [3, 9, 1, 3]", nil })
	if err != nil {
		t.Fatal(err)
	}
	// 3 and 1 first (9 is out of range, repeat dropped), then the unpicked, trimmed to 3 principles; the note stays.
	if ids(got) != "cabn" {
		t.Errorf("order = %s, want cabn", ids(got))
	}
	if !strings.Contains(prompt, "3. three") || !strings.Contains(prompt, `"q"`) {
		t.Errorf("prompt = %q", prompt)
	}
}

func TestRerankKeepsOriginalOnFailure(t *testing.T) {
	resp := principleResults("one", "two")
	for _, reply := range []struct {
		out string
		err error
	}{{"", errors.New("boom")}, {"no list", nil}, {"[7]", nil}} {
		got, err := Rerank(resp, "q", 5, func(string) (string, error) { return reply.out, reply.err })
		if err == nil || ids(got) != "abn" {
			t.Errorf("reply %q: err=%v order=%s", reply.out, err, ids(got))
		}
	}
}
