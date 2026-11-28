package distill

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/forge/forge/internal/db"
)

// Both tested models flagged non-contradicting lessons, and a flag hides them.
func TestConflictDetectionOffByDefault(t *testing.T) {
	t.Setenv("FORGE_CONFLICT_DETECTION", "")
	database, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(`{"choices":[{"message":{"content":"[]"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	d := New(database, Config{Provider: ProviderOpenAI, APIKey: "test", Model: "m", BaseURL: srv.URL})
	old := db.Principle{ID: "old", Type: "pattern", Title: "Use Redis", Narrative: "Redis is good.", ProjectID: "p"}
	if _, err := database.InsertPrinciple(&old); err != nil {
		t.Fatal(err)
	}
	if err := d.detectAndMarkConflicts([]db.Principle{{ID: "new", Title: "Avoid Redis", ProjectID: "p"}}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("LLM called %d times with detection off", calls)
	}
}
