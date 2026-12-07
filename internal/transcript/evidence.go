package transcript

import (
	"bufio"
	"encoding/json"
	"io"
	"path"
	"strings"
)

// Limits keep one artifact from flooding the index: a 32 MiB diff of generated
// assets must not become thousands of vectors.
const (
	maxDiffFileBytes     = 3000  // kept per changed file
	maxDiffArtifactBytes = 40000 // kept per diff artifact
	maxCommandBytes      = 1500
	maxStdoutBytes       = 3500
	maxStderrBytes       = 1000
)

// skippedDiffPath reports files whose diffs are data, not code: assets, lock
// files, minified and generated output.
func skippedDiffPath(p string) bool {
	lower := strings.ToLower(p)
	for _, part := range []string{"/assets/", "node_modules/", "/dist/", "/build/", "/.next/", "/vendor/"} {
		if strings.Contains("/"+lower, part) {
			return true
		}
	}
	base := path.Base(lower)
	switch base {
	case "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "cargo.lock", "go.sum", "bun.lockb", "poetry.lock":
		return true
	}
	for _, ext := range []string{".glb", ".gltf", ".bin", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico",
		".mp3", ".wav", ".mp4", ".woff", ".woff2", ".ttf", ".pdf", ".zip", ".map", ".min.js", ".min.css", ".lock", ".col.json"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	return false
}

// DiffChunks reads a unified git diff and returns chunks of what changed, one
// "diff <path>" piece per file. Only hunk headers and added or removed lines are
// kept. Data files are skipped and each file and the whole diff are capped.
func DiffChunks(r io.Reader, target int) ([]Chunk, error) {
	if target <= 0 {
		target = DefaultChunkBytes
	}
	br := bufio.NewReaderSize(r, 1<<20)
	pk := &packer{target: target}
	var (
		file      strings.Builder
		name      string
		skip      bool
		kept      int
		total     int
		finishErr error
	)
	emit := func() {
		if name != "" && !skip && file.Len() > 0 && total < maxDiffArtifactBytes {
			text := "diff " + name + "\n" + file.String() + "\n"
			total += len(text)
			for _, piece := range split(strings.ToValidUTF8(text, ""), target) {
				pk.add(piece)
			}
		}
		file.Reset()
		name, skip, kept = "", false, 0
	}
	for {
		raw, err := br.ReadBytes('\n')
		if len(raw) > 0 {
			ln := strings.TrimRight(string(raw), "\r\n")
			switch {
			case strings.HasPrefix(ln, "diff --git "):
				emit()
				name = diffName(ln)
				skip = skippedDiffPath(name)
			case skip || name == "" || total >= maxDiffArtifactBytes:
			case strings.HasPrefix(ln, "Binary files"):
				skip = true
			case strings.HasPrefix(ln, "@@"), strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"),
				strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
				if kept+len(ln)+1 <= maxDiffFileBytes {
					file.WriteString(ln)
					file.WriteByte('\n')
					kept += len(ln) + 1
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			finishErr = err
			break
		}
	}
	emit()
	return pk.finish(), finishErr
}

// diffName extracts the path from "diff --git a/x b/x".
func diffName(ln string) string {
	rest := strings.TrimPrefix(ln, "diff --git ")
	if i := strings.Index(rest, " b/"); i >= 0 {
		return strings.TrimPrefix(rest[:i], "a/")
	}
	return strings.TrimPrefix(strings.Fields(rest + " ")[0], "a/")
}

type hookPayload struct {
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input"`
	ToolResponse json.RawMessage `json:"tool_response"`
}

// HookChunks reads one tool-use payload (a command log or test report) and
// returns chunks of the tool, its command or target, and its output. A payload
// with no tool name yields nothing.
func HookChunks(r io.Reader, target int) ([]Chunk, error) {
	if target <= 0 {
		target = DefaultChunkBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return nil, err
	}
	var p hookPayload
	if json.Unmarshal(data, &p) != nil || p.ToolName == "" {
		return nil, nil
	}
	var b strings.Builder
	b.WriteString("tool: " + p.ToolName + "\n")

	var in map[string]json.RawMessage
	if json.Unmarshal(p.ToolInput, &in) == nil {
		for _, key := range []string{"command", "file_path", "path", "pattern", "url", "query", "description"} {
			if v := jsonString(in[key]); v != "" {
				b.WriteString(key + ": " + clip(v, maxCommandBytes) + "\n")
				if key == "command" || key == "file_path" {
					break
				}
			}
		}
	}

	var resp map[string]json.RawMessage
	if s := jsonString(p.ToolResponse); s != "" {
		b.WriteString("output: " + clip(s, maxStdoutBytes) + "\n")
	} else if json.Unmarshal(p.ToolResponse, &resp) == nil {
		if v := jsonString(resp["stdout"]); v != "" {
			b.WriteString("output: " + clip(v, maxStdoutBytes) + "\n")
		}
		if v := jsonString(resp["stderr"]); v != "" {
			b.WriteString("errors: " + clip(v, maxStderrBytes) + "\n")
		}
	}

	pk := &packer{target: target}
	for _, piece := range split(strings.ToValidUTF8(b.String(), ""), target) {
		pk.add(piece)
	}
	return pk.finish(), nil
}

func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

// clip keeps the first max bytes, cut on a rune boundary, with a marker.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + " [cut]"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
