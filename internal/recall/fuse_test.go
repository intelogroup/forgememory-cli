package recall

import (
	"fmt"
	"testing"

	"github.com/forge/forge/internal/db"
)

func TestFuseLimitsKeywordsOnlyWhenVectorsExist(t *testing.T) {
	keys := func(prefix string, n int) []db.RecallKey {
		var out []db.RecallKey
		for i := range n {
			out = append(out, db.RecallKey{Kind: db.RecallKindPrinciple, ID: fmt.Sprintf("%s%d", prefix, i)})
		}
		return out
	}
	// Weak keyword hits below the top 3 must not lift a document above a better vector match.
	got := fuse(keys("v", 20), append(keys("k", 3), keys("v", 20)[15]))
	for i, k := range got {
		if k.ID == "v15" && i < 15 {
			t.Errorf("v15 boosted to rank %d by a fourth keyword hit", i+1)
		}
	}
	if got := fuse(nil, keys("k", 8)); len(got) != 8 {
		t.Errorf("keyword-only fallback returned %d results, want 8", len(got))
	}
}

func TestFuseKeepsVectorOrderAndAppendsKeywordOnlyHits(t *testing.T) {
	key := func(id string) db.RecallKey { return db.RecallKey{Kind: db.RecallKindPrinciple, ID: id} }
	vec := []db.RecallKey{key("a"), key("b"), key("c")}
	got := fuse(vec, []db.RecallKey{key("c"), key("kw")})
	want := []db.RecallKey{key("a"), key("b"), key("c"), key("kw")}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("fuse = %v, want %v", got, want)
	}
}
