package collie

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChatImagePaths(t *testing.T) {
	sp := &Super{st: &State{}}
	var list []*Trigger
	add := func(id, source, machine, text string) {
		sp.st.Entries = append(sp.st.Entries, &Entry{ID: id, Role: "user", Thread: mainThread, Machine: machine, Text: text})
		list = append(list, &Trigger{Source: source, Thread: mainThread, Ref: id, Text: "引用\n附件：\n/old.png\n" + text})
	}
	add("1", "chat", "hub", "看 /example.png\r\n\r\n附件：\r\n/a b.PNG\r\n/c.jpg\r\n/d.jpeg\r\n/test.svg")
	add("2", "worker", "hub", "附件：\n/report.png")
	add("3", "chat", "local", "附件：\n/c.jpg\n/d.webp\n/e.gif")
	add("4", "chat", "wlc", "附件：\nC:\\图.png")
	add("5", "chat", "", "plain /path.png")
	if got := sp.chatImagePaths(t.Context(), list, ""); !slices.Equal(got, []string{"/a b.PNG", "/c.jpg", "/d.jpeg", "/d.webp", "/e.gif"}) {
		t.Fatal(got)
	}
	if got := sp.chatImagePaths(t.Context(), list, "wlc"); !slices.Equal(got, []string{"C:\\图.png"}) {
		t.Fatal(got)
	}
	add("6", "chat", "hub", "附件：\n/1.png\n/2.png\n/3.png\n/4.png")
	if got := sp.chatImagePaths(t.Context(), list, "hub"); len(got) != maxPromptImages+1 {
		t.Fatalf("expected all %d candidate paths for oversize skip notices, got %d: %v", maxPromptImages+1, len(got), got)
	}
	var many strings.Builder
	many.WriteString("附件：\n")
	for i := range maxPromptImageCandidates + 10 {
		many.WriteString("/many-")
		many.WriteString(strings.Repeat("0", 1))
		many.WriteRune(rune('a' + (i % 26)))
		many.WriteString(string(rune('A' + (i / 26))))
		many.WriteString(".png\n")
	}
	add("7", "chat", "hub", many.String())
	if got := sp.chatImagePaths(t.Context(), list, "hub"); len(got) != maxPromptImageCandidates {
		t.Fatalf("expected candidate cap %d, got %d", maxPromptImageCandidates, len(got))
	}
}

const testGIF = "R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw=="

func testUpload(t *testing.T, name string, size int64) string {
	t.Helper()
	path := filepath.Join(collieDir(), "uploads", "20261222", name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data, _ := base64.StdEncoding.DecodeString(testGIF)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if size != 0 {
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestPromptImageLimits(t *testing.T) {
	t.Setenv("COLLIE_HOME", t.TempDir())
	missing := filepath.Join(collieDir(), "uploads", "missing.gif")
	wrongMIME := testUpload(t, "wrong.png", 0)
	badExt := testUpload(t, "bad.bmp", 0)
	tooBig := testUpload(t, "big.gif", maxPromptImageBytes+1)
	bad := []string{missing, wrongMIME, badExt, tooBig, "../../outside.gif"}
	for _, inline := range []bool{true, false} {
		s := SendSpec{Text: "keep", ImagePaths: bad}
		text := []map[string]any{{"type": "text", "text": s.Text}}
		got := s.appendImages(text, inline)
		if len(got) != 1 {
			t.Fatalf("inline=%v expected text only, got %d blocks", inline, len(got))
		}
		gotText := got[0]["text"].(string)
		if !strings.HasPrefix(gotText, "keep\n\n[Note:") ||
			!strings.Contains(gotText, wrongMIME) || !strings.Contains(gotText, "MIME mismatch") ||
			!strings.Contains(gotText, tooBig) || !strings.Contains(gotText, promptImageSkipSingleSize) ||
			!strings.Contains(gotText, "file/image tools") {
			t.Fatalf("inline=%v missing expected skip notice: %q", inline, gotText)
		}
		for _, silent := range []string{missing, badExt, "../../outside.gif"} {
			if strings.Contains(gotText, silent) {
				t.Fatalf("inline=%v leaked unvalidated/non-image path %q in notice: %q", inline, silent, gotText)
			}
		}
	}
	cPath := testUpload(t, "c.gif", 2<<20)
	s := SendSpec{ImagePaths: []string{testUpload(t, "a.gif", 4<<20), testUpload(t, "b.gif", 4<<20),
		cPath, testUpload(t, "d.gif", 0)}}
	if got := s.appendImages(nil, false); len(got) != 3 {
		t.Fatal(len(got))
	}
	// Escaped text plus three base64 images would exceed the RPC line limit.
	text := []map[string]any{{"type": "text", "text": strings.Repeat("<", 600000)}}
	got := s.appendImages(text, true)
	if len(got) != 4 || got[3]["data"] != testGIF {
		t.Fatal(len(got))
	}
	gotText := got[0]["text"].(string)
	if !strings.Contains(gotText, cPath) || !strings.Contains(gotText, promptImageSkipRPCBudget) {
		t.Fatalf("expected RPC budget skip notice for c.gif, got tail: %q", gotText[max(0, len(gotText)-240):])
	}
	raw, _ := json.Marshal(map[string]any{"sessionId": "id", "prompt": got})
	if len(raw) >= engineRPCLineLimit {
		t.Fatal(len(raw))
	}
}

func TestNativeChatImageFrames(t *testing.T) {
	t.Setenv("COLLIE_HOME", t.TempDir())
	path := testUpload(t, "图.gif", 0)
	text := "看图\n\n附件：\n" + path
	for _, mode := range []string{"acp-images", "acp-text", "images", "images-rejected"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			ctx := engineTestContext(t)
			var d EngineDriver
			acp := strings.HasPrefix(mode, "acp-")
			if acp {
				d = phaseBDriver("agy", strings.TrimPrefix(mode, "acp-"), dir)
			} else {
				d = mockDriver(mode, dir)
			}
			defer d.Close(ctx)
			ref, err := d.Open(ctx, OpenSpec{Cwd: dir})
			if err != nil {
				t.Fatal(err)
			}
			nextEngineEvent[Ready](t, ctx, d)
			turn, err := d.Send(ctx, SendSpec{SessionRef: ref, Text: text, ImagePaths: []string{path}})
			if err != nil {
				t.Fatal(err)
			}
			if e := nextEngineEvent[TurnCompleted](t, ctx, d); e.Status != "completed" || e.TurnRef != turn {
				t.Fatal(e)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "frame"))
			if err != nil {
				t.Fatal(err)
			}
			var params map[string]any
			if err = json.Unmarshal(raw, &params); err != nil {
				t.Fatal(err)
			}
			key, id := "input", "threadId"
			if acp {
				key, id = "prompt", "sessionId"
			}
			blocks := params[key].([]any)
			first := blocks[0].(map[string]any)
			firstText := first["text"].(string)
			if params[id] != ref.ThreadID || first["type"] != "text" || !acp && first["text_elements"] == nil {
				t.Fatal(params)
			}
			if mode == "acp-text" || mode == "images-rejected" {
				wantReason := promptImageSkipCodexRejected
				if acp {
					wantReason = promptImageSkipUnsupported
				}
				if len(blocks) != 1 || !acp && turn.TurnID != "turn-2" {
					t.Fatal(params, turn)
				}
				if !strings.HasPrefix(firstText, text+"\n\n[Note:") ||
					!strings.Contains(firstText, path) ||
					!strings.Contains(firstText, wantReason) ||
					!strings.Contains(firstText, "file/image tools") {
					t.Fatalf("missing fallback skip notice in %s: %q", mode, firstText)
				}
				return
			}
			if firstText != text {
				t.Fatalf("unexpected text mutation in %s: %q", mode, firstText)
			}
			if len(blocks) != 2 {
				t.Fatal(params)
			}
			img := blocks[1].(map[string]any)
			if acp {
				if img["type"] != "image" || img["mimeType"] != "image/gif" || img["data"] != testGIF {
					t.Fatal(img)
				}
			} else if img["type"] != "localImage" || img["path"] != path {
				t.Fatal(img)
			}
		})
	}
}
