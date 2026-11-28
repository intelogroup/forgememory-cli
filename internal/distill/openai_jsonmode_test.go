package distill

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// json_object mode cannot return a bare array: models then answer with one object
// (lessons silently lost) or put the array in `refusal` (content empty).
func TestOpenAIJSONModeOnlyForObjectPrompts(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		json.NewDecoder(r.Body).Decode(&body)
		w.Write([]byte(`{"choices":[{"message":{"content":"[]"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()
	d := New(nil, Config{Provider: ProviderOpenAI, APIKey: "test", Model: "m", BaseURL: srv.URL})
	for prompt, want := range map[string]bool{
		buildConflictPrompt(nil, nil):           false,
		"Return a JSON array of patterns.":      false,
		"Return JSON only: an array of objects": false,
		"Return ONLY the JSON object, no text.": true,
	} {
		if _, err := d.callOpenAI(prompt); err != nil {
			t.Fatal(err)
		}
		if _, got := body["response_format"]; got != want {
			t.Errorf("response_format sent = %v, want %v for prompt %.60q", got, want, prompt)
		}
	}
}
