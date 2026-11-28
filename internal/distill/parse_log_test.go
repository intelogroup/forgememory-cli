package distill

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

// The batch is still marked distilled (#38), so the loss must at least be visible.
func TestParsePrinciplesLogsUnreadableReply(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	d := &Distiller{}
	if _, err := d.parsePrinciples(`{"title": "x", "concepts": ["gotcha"]}`, "p", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "lessons lost") {
		t.Fatalf("no warning logged: %q", buf.String())
	}
}
