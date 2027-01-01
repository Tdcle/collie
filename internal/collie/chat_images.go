package collie

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxPromptImages          = 8
	maxPromptImageCandidates = 64
	maxPromptImageBytes      = 4 << 20
	maxPromptImageTotal      = 10 << 20

	promptImageSkipCount         = "exceeds max image count (8)"
	promptImageSkipSingleSize    = "exceeds single-image size limit (4 MiB)"
	promptImageSkipTotalSize     = "exceeds total image size limit (10 MiB)"
	promptImageSkipRPCBudget     = "exceeds RPC frame size budget"
	promptImageSkipUnsupported   = "engine does not support image input"
	promptImageSkipCodexRejected = "engine rejected localImage input; fell back to plain text"
)

type skippedPromptImage struct {
	Path   string
	Reason string
}

func promptImageSkipMIMEMismatch(expected, detected string) string {
	return fmt.Sprintf("MIME mismatch (expected %s, detected %s)", expected, detected)
}

func formatSkippedPromptImagesNotice(skipped []skippedPromptImage) string {
	if len(skipped) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Note: the following attached images were not sent to the model; inspect them on demand with file/image tools if needed:")
	for _, item := range skipped {
		fmt.Fprintf(&b, "\n- %s (%s)", item.Path, item.Reason)
	}
	b.WriteByte(']')
	return b.String()
}

func appendPromptTextNotice(text, notice string) string {
	if notice == "" {
		return text
	}
	if strings.TrimSpace(text) == "" {
		return notice
	}
	return strings.TrimRight(text, "\n") + "\n\n" + notice
}

func appendSkippedNoticeToTextBlock(baseText string, blocks []map[string]any, threadID string, skipped []skippedPromptImage) []map[string]any {
	if len(skipped) == 0 || len(blocks) == 0 || blocks[0]["type"] != "text" {
		return blocks
	}
	notice := formatSkippedPromptImagesNotice(skipped)
	if notice == "" {
		return blocks
	}
	updated := make(map[string]any, len(blocks[0]))
	for k, v := range blocks[0] {
		updated[k] = v
	}
	updated["text"] = appendPromptTextNotice(baseText, notice)
	out := slices.Clone(blocks)
	out[0] = updated
	raw, err := json.Marshal([]any{threadID, out})
	if err != nil || len(raw)+256 >= engineRPCLineLimit {
		return blocks
	}
	return out
}

func sniffRootImageMIME(root *os.Root, rel string) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, 512))
	if err != nil {
		return "", err
	}
	return http.DetectContentType(head), nil
}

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
			if len(paths) == maxPromptImageCandidates {
				return paths
			}
		}
	}
	return paths
}

// Validate on the engine host. Never expand arbitrary paths from chat text.
func (s SendSpec) appendImages(blocks []map[string]any, inline bool) []map[string]any {
	out, _ := s.appendImagesWithSkipped(blocks, inline)
	return out
}

func (s SendSpec) appendImagesWithSkipped(blocks []map[string]any, inline bool) ([]map[string]any, []skippedPromptImage) {
	if len(s.ImagePaths) == 0 {
		return blocks, nil
	}
	dir := filepath.Join(collieDir(), "uploads")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return blocks, nil
	}
	defer root.Close()
	// Account for JSON escaping, the largest RPC ID, envelope, notice header and newline.
	header, _ := json.Marshal([]any{s.ThreadID, blocks})
	budget := engineRPCLineLimit - len(header) - 1024
	left := maxPromptImageTotal
	added := 0
	seen := make(map[string]bool, len(s.ImagePaths))
	var skipped []skippedPromptImage
	addSkip := func(path, reason string) {
		skipped = append(skipped, skippedPromptImage{Path: path, Reason: reason})
		budget -= 6 * (len(path) + len(reason) + 16)
	}
	for _, path := range s.ImagePaths {
		if seen[path] {
			continue
		}
		seen[path] = true
		mime := promptImageMIME[strings.ToLower(filepath.Ext(path))]
		rel, err := filepath.Rel(dir, path)
		if mime == "" || err != nil || !filepath.IsLocal(rel) || filepath.Clean(path) != path {
			continue
		}
		info, err := root.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() || secretFile("", info) || info.Size() <= 0 {
			continue
		}
		if added >= maxPromptImages {
			if detected, serr := sniffRootImageMIME(root, rel); serr == nil {
				if detected != mime {
					addSkip(path, promptImageSkipMIMEMismatch(mime, detected))
				} else {
					addSkip(path, promptImageSkipCount)
				}
			}
			continue
		}
		if info.Size() > maxPromptImageBytes {
			if detected, serr := sniffRootImageMIME(root, rel); serr == nil {
				if detected != mime {
					addSkip(path, promptImageSkipMIMEMismatch(mime, detected))
				} else {
					addSkip(path, promptImageSkipSingleSize)
				}
			}
			continue
		}
		if info.Size() > int64(left) {
			if detected, serr := sniffRootImageMIME(root, rel); serr == nil {
				if detected != mime {
					addSkip(path, promptImageSkipMIMEMismatch(mime, detected))
				} else {
					addSkip(path, promptImageSkipTotalSize)
				}
			}
			continue
		}
		cost := 6*len(path) + 64 // worst-case JSON escaping
		if inline {
			cost = base64.StdEncoding.EncodedLen(int(info.Size())) + 64
		}
		if cost > budget {
			if detected, serr := sniffRootImageMIME(root, rel); serr == nil {
				if detected != mime {
					addSkip(path, promptImageSkipMIMEMismatch(mime, detected))
				} else {
					addSkip(path, promptImageSkipRPCBudget)
				}
			}
			continue
		}
		f, err := root.Open(rel)
		if err != nil {
			continue
		}
		data := make([]byte, info.Size())
		_, err = io.ReadFull(f, data)
		f.Close()
		if err != nil {
			continue
		}
		if detected := http.DetectContentType(data); detected != mime {
			addSkip(path, promptImageSkipMIMEMismatch(mime, detected))
			continue
		}
		block := map[string]any{"type": "localImage", "path": path}
		if inline {
			block = map[string]any{"type": "image", "mimeType": mime, "data": base64.StdEncoding.EncodeToString(data)}
		}
		blocks = append(blocks, block)
		budget -= cost
		left -= len(data)
		added++
	}
	if len(skipped) > 0 && len(blocks) > 0 && blocks[0]["type"] == "text" {
		baseText, _ := blocks[0]["text"].(string)
		blocks = appendSkippedNoticeToTextBlock(baseText, blocks, s.ThreadID, skipped)
	}
	return blocks, skipped
}

func (s SendSpec) skippedUnsupportedImages() []skippedPromptImage {
	if len(s.ImagePaths) == 0 {
		return nil
	}
	dir := filepath.Join(collieDir(), "uploads")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	seen := make(map[string]bool, len(s.ImagePaths))
	var skipped []skippedPromptImage
	for _, path := range s.ImagePaths {
		if seen[path] {
			continue
		}
		seen[path] = true
		mime := promptImageMIME[strings.ToLower(filepath.Ext(path))]
		rel, err := filepath.Rel(dir, path)
		if mime == "" || err != nil || !filepath.IsLocal(rel) || filepath.Clean(path) != path {
			continue
		}
		info, err := root.Lstat(rel)
		if err != nil || !info.Mode().IsRegular() || secretFile("", info) || info.Size() <= 0 {
			continue
		}
		detected, serr := sniffRootImageMIME(root, rel)
		if serr != nil {
			continue
		}
		if detected != mime {
			skipped = append(skipped, skippedPromptImage{Path: path, Reason: promptImageSkipMIMEMismatch(mime, detected)})
		} else {
			skipped = append(skipped, skippedPromptImage{Path: path, Reason: promptImageSkipUnsupported})
		}
	}
	return skipped
}
