// Package transcript turns a Claude Code JSONL transcript into text chunks small
// enough for the embedding model (mxbai-embed-large reads about 512 tokens).
//
// Only what the user and the assistant said is kept. Tool calls, tool results,
// sidechain (subagent) messages and injected "<...>" blocks are left out: they
// are most of the bytes and bury the signal.
package transcript

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// DefaultChunkBytes keeps a chunk inside the embedding model's context.
const DefaultChunkBytes = 1500

// Chunk is one embeddable piece of a transcript. Hash is the sha256 of Text, so
// the same text in two copies of a growing transcript shares one vector.
type Chunk struct {
	Text string
	Hash string
}

type line struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Message     struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// Chunks reads a JSONL transcript and returns its chunks in order. Greedy packing
// means every chunk except the last of a shorter copy equals the same chunk of a
// longer copy of the same transcript. Malformed lines are skipped.
func Chunks(r io.Reader, target int) ([]Chunk, error) {
	if target <= 0 {
		target = DefaultChunkBytes
	}
	br := bufio.NewReaderSize(r, 1<<20)
	pk := &packer{target: target}
	add := pk.add
	for {
		raw, err := br.ReadBytes('\n')
		if len(raw) > 0 {
			for _, msg := range messages(raw) {
				for _, piece := range split(msg, target) {
					add(piece)
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return pk.finish(), err
		}
	}
	return pk.finish(), nil
}

// packer fills chunks greedily up to target bytes.
type packer struct {
	target int
	out    []Chunk
	buf    strings.Builder
}

func (p *packer) flush() {
	text := strings.TrimSpace(p.buf.String())
	p.buf.Reset()
	if text == "" {
		return
	}
	sum := sha256.Sum256([]byte(text))
	p.out = append(p.out, Chunk{Text: text, Hash: hex.EncodeToString(sum[:])})
}

func (p *packer) add(piece string) {
	if p.buf.Len() > 0 && p.buf.Len()+len(piece) > p.target {
		p.flush()
	}
	p.buf.WriteString(piece)
}

func (p *packer) finish() []Chunk {
	p.flush()
	return p.out
}

// messages returns "role: text\n\n" for each text block of a user or assistant
// line, or nothing for any other line.
func messages(raw []byte) []string {
	var l line
	if json.Unmarshal(raw, &l) != nil || l.IsSidechain {
		return nil
	}
	if l.Type != "user" && l.Type != "assistant" {
		return nil
	}
	var texts []string
	var s string
	if json.Unmarshal(l.Message.Content, &s) == nil {
		texts = append(texts, s)
	} else {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(l.Message.Content, &blocks) != nil {
			return nil
		}
		for _, b := range blocks {
			if b.Type == "text" {
				texts = append(texts, b.Text)
			}
		}
	}
	var out []string
	for _, t := range texts {
		t = strings.ToValidUTF8(strings.TrimSpace(t), "")
		// Injected reminders, hook output and command wrappers start with "<".
		if t == "" || (l.Type == "user" && strings.HasPrefix(t, "<")) {
			continue
		}
		out = append(out, l.Type+": "+t+"\n\n")
	}
	return out
}

// split cuts s into pieces of at most max bytes, preferring a paragraph, then a
// line, then a space break in the back half, and never inside a UTF-8 rune.
func split(s string, max int) []string {
	if len(s) <= max {
		return []string{s}
	}
	var out []string
	for len(s) > max {
		cut := breakPoint(s, max)
		out = append(out, s[:cut])
		s = s[cut:]
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

func breakPoint(s string, max int) int {
	window := s[:max]
	for _, sep := range []string{"\n\n", "\n", " "} {
		if i := strings.LastIndex(window, sep); i >= max/2 {
			return i + len(sep)
		}
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 {
		return max
	}
	return cut
}
