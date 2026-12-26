package turnprep

import (
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// historyGalleryFileURL is turn-history.ts's GALLERY_FILE_URL.
var historyGalleryFileURL = lazyre.New(`^http://(localhost|127\.0\.0\.1):[0-9]+/api/gallery/cache/([A-Za-z0-9._-]+)$`)

// historyFilePartInGo is turn-history.ts's (G247).
func historyFilePartInGo(po *jsonx.Object) bool {
	if typ, _ := po.Val("type").(string); typ != "file" {
		return false
	}
	if ref, ok := po.Get("providerReference"); ok && ref != nil {
		return false
	}
	u, _ := po.Val("url").(string)
	m := historyGalleryFileURL.FindStringSubmatch(u)
	if m == nil || m[2] == "." || m[2] == ".." {
		return false
	}
	mt, _ := po.Val("mediaType").(string)
	return mt != "" && mt != "application/pdf"
}

// historyFiles is turnHistoryForGo's file test over the history it hands
// over (the excluded images already notes): whether it has file parts, all
// of them ones Go's runner processes when filesOn, or why Node converts.
func historyFiles(msgs []any, filesOn bool) (files bool, why string) {
	for _, m := range msgs {
		mo, ok := jsonx.AsObject(m)
		if !ok {
			continue
		}
		parts, _ := mo.Val("parts").([]any)
		for _, part := range parts {
			po, ok := jsonx.AsObject(part)
			if !ok {
				continue
			}
			if typ, _ := po.Val("type").(string); typ != "file" && typ != "reasoning-file" {
				continue
			}
			if !filesOn || !historyFilePartInGo(po) {
				return false, "a file part: Node converts the history"
			}
			files = true
		}
	}
	return files, ""
}

// turnHasFiles is convertTurnHistory's recordTurnAttachments test:
// turnUserMessages (after the last assistant message) with a filePartsOf
// entry.
func turnHasFiles(msgs []any) bool {
	start := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if mo, ok := jsonx.AsObject(msgs[i]); ok && mo.Val("role") == "assistant" {
			start = i + 1
			break
		}
	}
	for _, m := range msgs[start:] {
		mo, ok := jsonx.AsObject(m)
		if !ok || mo.Val("role") != "user" {
			continue
		}
		parts, _ := mo.Val("parts").([]any)
		for _, part := range parts {
			po, ok := jsonx.AsObject(part)
			if !ok {
				continue
			}
			if u, _ := po.Val("url").(string); po.Val("type") == "file" && u != "" {
				return true
			}
		}
	}
	return false
}
