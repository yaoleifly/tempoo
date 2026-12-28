package turns

// G247: the steps prepare runs after the conversion of a history with file
// parts (server.ts convertTurnHistory), in Go's runner, for the histories
// turn-history.ts's turnHistoryForGo hands over with `files`: a model that
// sees images, no remote workspace, and every file part a gallery-cache URL
// of this server (historyGalleryURL) that is not a PDF.
//
//   - recordTurnAttachments: the turn's files saved under attachments/ and
//     recorded in their messages' metadata (the runner's TurnFiles hook,
//     G142's Go recorder);
//   - processFilePartsToText: an assistant's file inlined from the gallery
//     cache; a user's image inlined (its type sniffed from the bytes), an
//     audio part dropped, any other file saved for the tools and named in a
//     note; then a path note after each user image (addAttachmentPathNotes);
//   - the old-image offload (R4b, imageoffload.go);
//   - the vision relay and the strip do nothing for a model that sees.
//
// A file not on disk (Node fetches it over loopback), a name Go would save
// differently, or a missing recorder leaves the whole step to Node.

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/attachments"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// HistoryFilesEnv tells Node that Go's runner also runs the steps after the
// conversion of a history with gallery-cache file parts (G247). Kill
// switch ALMA_NODE_TURN_HISTORY_FILES=1.
const HistoryFilesEnv = "ALMA_GO_TURN_HISTORY_FILES"

// historyGalleryURL is the file part URL turn-history.ts's
// historyFilePartInGo takes: this server's gallery cache, a plain name.
var historyGalleryURL = lazyre.New(`^http://(localhost|127\.0\.0\.1):[0-9]+/api/gallery/cache/([A-Za-z0-9._-]+)$`)

// HistoryGalleryName is the gallery-cache name of a file part URL Go's
// runner reads, or "".
func HistoryGalleryName(u string) string {
	m := historyGalleryURL.FindStringSubmatch(u)
	if m == nil || m[2] == "." || m[2] == ".." {
		return ""
	}
	return m[2]
}

// historyFilesRecorder records the turn's files (recordTurnAttachments).
type historyFilesRecorder interface {
	RecordTurnFiles(ctx context.Context, threadID string) bool
}

// RecordTurnFiles is the runner's TurnFiles hook.
func (c presendCarrier) RecordTurnFiles(ctx context.Context, threadID string) bool {
	if c.t == nil || c.t.r == nil || c.t.r.TurnFiles == nil {
		return false
	}
	rec := c.t.r.TurnFiles()
	return rec != nil && rec(ctx, threadID)
}

// historyFilesInGo runs the steps after the conversion; why names what
// Node runs instead.
//
// nodeLess: Node holds no turn to hand the history to, so a record Go
// cannot make is logged and the turn goes on (its files are saved; only
// the message metadata misses them) rather than failing on history-node's
// "unknown turn" (Discord: 光明).
func historyFilesInGo(ctx context.Context, b Bridge, req *TurnHistoryRequest, threadID string, msgs []ai.ModelMessage, nodeLess bool) ([]ai.ModelMessage, string) {
	if req.VisionInput == nil || !*req.VisionInput || req.ImageOffloadAt == nil || req.AttachmentsDir == "" || req.GalleryCacheDir == "" {
		return nil, "files without a seeing model or the offload's inputs"
	}
	msgs, why := processFilePartsInGo(msgs, req.GalleryCacheDir, req.AttachmentsDir)
	if why == "" {
		msgs, why = offloadOldImages(msgs, req.AttachmentsDir, *req.ImageOffloadAt)
	}
	if why != "" {
		return nil, why
	}
	// Recorded last: a fallback before it leaves Node one record of the
	// turn's files (the files written so far are the ones Node writes).
	if req.RecordAttachments {
		rec, ok := b.(historyFilesRecorder)
		if !ok || !rec.RecordTurnFiles(ctx, threadID) {
			if !nodeLess {
				return nil, "the turn's files are recorded by Node"
			}
			log.Printf("[turns] thread %s: the turn's files were not recorded (Node-less turn)", threadID)
		}
	}
	return msgs, ""
}

// fileDataURL is normalizeFilePartData for the URL parts the conversion
// makes ("" for anything else).
func fileDataURL(d any) string {
	switch x := d.(type) {
	case provider.FileData:
		if x.Type == "url" {
			return x.URL
		}
	case *url.URL:
		if x != nil {
			return x.String()
		}
	case string:
		return x
	}
	return ""
}

// galleryBytes is inlineLocalFileUrl's disk tier; ok false where Node
// would go on to its loopback fetch.
func galleryBytes(dir, u string) ([]byte, bool) {
	name := HistoryGalleryName(u)
	if name == "" {
		return nil, false
	}
	decoded, err := url.PathUnescape(name)
	if err != nil || !utf8.ValidString(decoded) || decoded == "" || decoded == "." || decoded == ".." ||
		strings.ContainsAny(decoded, "/\\\x00") {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(dir, decoded))
	if err != nil {
		return nil, false
	}
	return b, true
}

// sniffImageMediaType is image-utils.ts's.
func sniffImageMediaType(b []byte) string {
	if len(b) < 4 {
		return ""
	}
	switch {
	case b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return "image/jpeg"
	case b[0] == 0x89 && b[1] == 0x50 && b[2] == 0x4e && b[3] == 0x47:
		return "image/png"
	case b[0] == 0x47 && b[1] == 0x49 && b[2] == 0x46 && b[3] == 0x38:
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// inlineGallery is inlineLocalFileUrl's answer for a file on disk.
func inlineGallery(b []byte, mediaType string) (string, string) {
	typ := sniffImageMediaType(b)
	if typ == "" {
		typ = mediaType
	}
	if typ == "" {
		typ = "image/png"
	}
	return typ, "data:" + typ + ";base64," + base64.StdEncoding.EncodeToString(b)
}

// attachmentSize is attachmentFiles.ts / turnAttachments.ts formatSize.
func attachmentSize(n float64) string {
	if n >= 1_048_576 {
		return jsToFixed(n/1_048_576, 1) + " MB"
	}
	return jsonx.FormatNumber(math.Max(1, jsRound(n/1024))) + " KB"
}

// savedAttachmentNote is attachmentFiles.ts's.
func savedAttachmentNote(filename, mediaType string, n int, path string) string {
	label := "file"
	if filename != "" {
		label = `"` + filename + `"`
	}
	if mediaType == "" {
		mediaType = "unknown type"
	}
	return fmt.Sprintf("[Attachment %s (%s, %s) was uploaded by the user and saved to: %s\n"+
		"Read or process it from that path with your tools; when you hand this work to another agent (alma herdr new/send, alma personal dispatch), put this path in the task.]",
		label, mediaType, attachmentSize(float64(n)), path)
}

// sentFileNote is attachmentFiles.ts's: a file the assistant sent, in its own
// message. path "" is one that could not be saved.
func sentFileNote(filename, mediaType string, n int, path string) string {
	label := "file"
	if filename != "" {
		label = `"` + filename + `"`
	}
	note := fmt.Sprintf("[File sent to the user: %s (%s, %s).", label, mediaType, attachmentSize(float64(n)))
	if path != "" {
		note += " A copy is at: " + path
	}
	return note + "]"
}

// omittedAttachmentNote is unsupportedPlaceholder's text for a part with
// no inline bytes (no size).
func omittedAttachmentNote(filename, mediaType string) string {
	label := ""
	if filename != "" {
		label = ` "` + filename + `"`
	}
	if mediaType == "" {
		mediaType = "unknown type"
	}
	return "[Attachment" + label + " (" + mediaType + ") omitted — the current model cannot take this kind of file as input. " +
		"If it matters, ask the user for a link, a screenshot, or a transcript instead.]"
}

// attachmentNotePrefix is ATTACHMENT_NOTE_PREFIX.
const attachmentNotePrefix = "[Attachment saved:"

// attachmentPathNote is turnAttachments.ts's (no remote copy: the files
// gate leaves a remote workspace to Node).
func attachmentPathNote(d *jsonx.Object) string {
	filename, _ := d.Val("filename").(string)
	mediaType, _ := d.Val("mediaType").(string)
	p, _ := d.Val("path").(string)
	size, _ := d.Val("size").(float64)
	w, _ := d.Val("width").(float64)
	h, _ := d.Val("height").(float64)
	label := "file"
	switch {
	case filename != "":
		label = `"` + filename + `"`
	case strings.HasPrefix(mediaType, "image/"):
		label = "image"
	}
	dims := ""
	if w != 0 && h != 0 {
		dims = ", " + jsonx.FormatNumber(w) + "x" + jsonx.FormatNumber(h)
	}
	return attachmentNotePrefix + " " + label + " (" + mediaType + dims + ", " + attachmentSize(size) + ") from the user is at " + p + ". " +
		"Open it with Read when you can see images; when you hand this work to another agent (alma herdr new/send, alma personal dispatch), put this path in the task.]"
}

// processFilePartsInGo is processFilePartsToText (and its
// withAttachmentPathNotes) for the parts the files gate lets through.
func processFilePartsInGo(msgs []ai.ModelMessage, galleryDir, attachmentsDir string) ([]ai.ModelMessage, string) {
	out := make([]ai.ModelMessage, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if !m.HasParts() {
			continue
		}
		switch m.Role {
		case "assistant":
			parts := make([]ai.ModelPart, 0, len(m.Parts))
			for _, p := range m.Parts {
				if p.Type != "file" && p.Type != "reasoning-file" {
					parts = append(parts, p)
					continue
				}
				u := fileDataURL(p.Data)
				if u == "" || strings.HasPrefix(u, "data:") {
					parts = append(parts, p)
					continue
				}
				b, ok := galleryBytes(galleryDir, u)
				if !ok {
					return nil, "an assistant file not in the gallery cache"
				}
				// A model turn takes pictures only: a video the agent sent
				// goes as its path, not as 60 MB of base64 in every request.
				if p.MediaType != "" && !strings.HasPrefix(p.MediaType, "image/") && len(b) > 0 {
					saved, ok, err := attachments.Materialize(attachmentsDir, b, p.Filename, p.MediaType)
					switch {
					case !ok:
						return nil, "an attachment's file name"
					case err != nil:
						log.Printf("[processFilePartsToText] Failed to save the assistant's file for tools: %v", err)
						saved = ""
					}
					parts = append(parts, ai.ModelPart{Type: "text", Text: sentFileNote(p.Filename, p.MediaType, len(b), saved)})
					continue
				}
				p.MediaType, p.Data = inlineGallery(b, p.MediaType)
				parts = append(parts, p)
			}
			out[i].Parts = parts
		case "user":
			parts := make([]ai.ModelPart, 0, len(m.Parts))
			for _, p := range m.Parts {
				if p.Type != "file" {
					parts = append(parts, p)
					continue
				}
				u := fileDataURL(p.Data)
				if u == "" || strings.HasPrefix(u, "data:") || p.MediaType == "" || p.MediaType == "application/pdf" {
					return nil, "a file part Go does not process"
				}
				if strings.HasPrefix(p.MediaType, "audio/") {
					log.Printf("[processFilePartsToText] Skipping audio file part: %s", p.MediaType)
					continue
				}
				b, ok := galleryBytes(galleryDir, u)
				if !ok {
					return nil, "a file not in the gallery cache"
				}
				if !strings.HasPrefix(p.MediaType, "image/") {
					// saveForTools, else unsupportedPlaceholder.
					text := omittedAttachmentNote(p.Filename, p.MediaType)
					if len(b) > 0 {
						saved, ok, err := attachments.Materialize(attachmentsDir, b, p.Filename, p.MediaType)
						switch {
						case !ok:
							return nil, "an attachment's file name"
						case err != nil:
							log.Printf("[processFilePartsToText] Failed to save attachment for tools: %v", err)
						default:
							log.Printf("[processFilePartsToText] Saved %s attachment for tools: %s", p.MediaType, saved)
							text = savedAttachmentNote(p.Filename, p.MediaType, len(b), saved)
						}
					}
					parts = append(parts, ai.ModelPart{Type: "text", Text: text})
					continue
				}
				p.MediaType, p.Data = inlineGallery(b, p.MediaType)
				parts = append(parts, p)
			}
			parts, why := addAttachmentPathNotes(parts, attachmentsDir)
			if why != "" {
				return nil, why
			}
			out[i].Parts = parts
		}
	}
	return out, ""
}

// addAttachmentPathNotes is turnAttachments.ts's, with no remote copy.
func addAttachmentPathNotes(parts []ai.ModelPart, dir string) ([]ai.ModelPart, string) {
	isImage := func(p ai.ModelPart) bool { return p.Type == "file" && strings.HasPrefix(p.MediaType, "image/") }
	hasImage := false
	for _, p := range parts {
		if isImage(p) {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return parts, ""
	}
	out := make([]ai.ModelPart, 0, len(parts)+2)
	for i, p := range parts {
		out = append(out, p)
		s, _ := p.Data.(string)
		if !isImage(p) || !strings.HasPrefix(s, "data:") {
			continue
		}
		if i+1 < len(parts) && parts[i+1].Type == "text" && strings.HasPrefix(parts[i+1].Text, attachmentNotePrefix) {
			continue
		}
		comma := strings.IndexByte(s, ',')
		if comma < 0 {
			continue
		}
		b := nodeBase64(s[comma+1:])
		if len(b) == 0 {
			continue
		}
		f, ok := attachments.PrepareTurnFile(dir, b, p.Filename, p.MediaType)
		if !ok {
			return nil, "an image's saved name or size"
		}
		if err := f.Write(); err != nil {
			log.Printf("[attachments] failed to save an image the user sent: %v", err)
			continue
		}
		out = append(out, ai.ModelPart{Type: "text", Text: attachmentPathNote(f.Desc)})
	}
	return out, ""
}
