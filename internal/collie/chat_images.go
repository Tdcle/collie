package collie

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxPromptImages     = 8
	maxPromptImageBytes = 4 << 20
	maxPromptImageTotal = 10 << 20
)

var promptImageMIME = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp",
}

// Only parse the composer's attachment footer in the original user entry.
// The assembled prompt also contains quotes, project memory and tool output.
func (sp *Super) chatImagePaths(ctx context.Context, list []*Trigger, machine string) []string {
	var paths []string
	for _, t := range list {
		if t.Source != "chat" || t.Thread != mainThread || !strings.Contains(t.Text, "附件：") {
			continue
		}
		e := sp.chatEntry(ctx, t.Ref)
		if e == nil || e.Role != "user" || e.Thread != mainThread || normalizeRoutedMachine(e.Machine) != normalizeRoutedMachine(machine) {
			continue
		}
		text := "\n" + strings.ReplaceAll(e.Text, "\r\n", "\n")
		const marker = "\n附件：\n"
		i := strings.LastIndex(text, marker)
		if i < 0 {
			continue
		}
		for line := range strings.SplitSeq(text[i+len(marker):], "\n") {
			path := strings.TrimSpace(line)
			if promptImageMIME[strings.ToLower(filepath.Ext(path))] == "" || slices.Contains(paths, path) {
				continue
			}
			paths = append(paths, path)
			if len(paths) == maxPromptImages {
				return paths
			}
		}
	}
	return paths
}

// Validate on the engine host. Never expand arbitrary paths from chat text.
func (s SendSpec) appendImages(blocks []map[string]any, inline bool) []map[string]any {
	if len(s.ImagePaths) == 0 {
		return blocks
	}
	dir := filepath.Join(collieDir(), "uploads")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return blocks
	}
	defer root.Close()
	// Account for JSON escaping, the largest RPC ID, envelope and newline.
	header, _ := json.Marshal([]any{s.ThreadID, blocks})
	budget := engineRPCLineLimit - len(header) - 256
	left := maxPromptImageTotal
	for _, path := range s.ImagePaths[:min(len(s.ImagePaths), maxPromptImages)] {
		mime := promptImageMIME[strings.ToLower(filepath.Ext(path))]
		rel, err := filepath.Rel(dir, path)
		if mime == "" || err != nil || !filepath.IsLocal(rel) || filepath.Clean(path) != path {
			continue
		}
		info, err := root.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() || secretFile("", info) || info.Size() <= 0 || info.Size() > int64(min(left, maxPromptImageBytes)) {
			continue
		}
		cost := 6*len(path) + 64 // worst-case JSON escaping
		if inline {
			cost = base64.StdEncoding.EncodedLen(int(info.Size())) + 64
		}
		if cost > budget {
			continue
		}
		f, err := root.Open(rel)
		if err != nil {
			continue
		}
		data := make([]byte, info.Size())
		_, err = io.ReadFull(f, data)
		f.Close()
		if err != nil || http.DetectContentType(data) != mime {
			continue
		}
		block := map[string]any{"type": "localImage", "path": path}
		if inline {
			block = map[string]any{"type": "image", "mimeType": mime, "data": base64.StdEncoding.EncodeToString(data)}
		}
		blocks = append(blocks, block)
		budget -= cost
		left -= len(data)
	}
	return blocks
}
