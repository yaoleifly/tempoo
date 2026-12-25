package turns

// imageOffload.ts in Go (request build R4b): a long thread's oldest images
// go out as a note naming where each one is, half the threshold at a time,
// so the request's prefix changes once per batch (GitHub alma-releases#897).
// Settings → Chat → Advanced sets the threshold (turnprep.ImageOffloadAt).

import (
	"encoding/base64"
	"fmt"
	"log"
	"net/url"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/attachments"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// offloadedImageCount is how many of total images, oldest first, go out as
// a path instead; at 0: none.
func offloadedImageCount(total, at int) int {
	if at <= 0 || total < at {
		return 0
	}
	batch := (at + 1) / 2
	return (total - (at - batch)) / batch * batch
}

// offloadIsImage is imageOffload.ts's isImageBlock.
func offloadIsImage(typ, mediaType string) bool {
	switch typ {
	case "image", "image-data", "image-url":
		return true
	case "file", "file-data", "media":
		return strings.HasPrefix(mediaType, "image")
	}
	return false
}

// offloadSource is sourceOf's answer: the image's bytes or its URL.
type offloadSource struct {
	bytes []byte
	url   string
	ok    bool
}

var (
	offloadSchemeURL = lazyre.New(`(?i)^[a-z][a-z0-9+.-]*://`)
	offloadBase64Hdr = lazyre.New(`(?i);base64`)
)

func offloadSourceString(s string) offloadSource {
	if strings.HasPrefix(s, "data:") {
		comma := strings.IndexByte(s, ',')
		if comma > 0 && offloadBase64Hdr.MatchString(s[:comma]) {
			return offloadSource{bytes: nodeBase64(s[comma+1:]), ok: true}
		}
		return offloadSource{}
	}
	if offloadSchemeURL.MatchString(s) {
		return offloadSource{url: s, ok: true}
	}
	return offloadSource{bytes: nodeBase64(s), ok: true}
}

// offloadSourceOf is sourceOfValue over the values a Go part carries.
func offloadSourceOf(v any) offloadSource {
	switch x := v.(type) {
	case string:
		return offloadSourceString(x)
	case []byte:
		return offloadSource{bytes: x, ok: true}
	case *url.URL:
		if x != nil {
			return offloadSource{url: x.String(), ok: true}
		}
	case provider.FileData:
		switch x.Type {
		case "data":
			return offloadSourceString(x.Data)
		case "url":
			return offloadSourceString(x.URL)
		}
	}
	return offloadSource{}
}

// nodeBase64 is Buffer.from(s, 'base64'): the URL-safe alphabet too,
// anything else skipped, decoding stops at the first '='.
func nodeBase64(s string) []byte {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '=':
			i = len(s)
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			b.WriteByte(c)
		case c == '-':
			b.WriteByte('+')
		case c == '_':
			b.WriteByte('/')
		}
	}
	t := b.String()
	if len(t)%4 == 1 {
		t = t[:len(t)-1] // a lone sixth of a byte decodes to nothing
	}
	out, err := base64.RawStdEncoding.DecodeString(t)
	if err != nil {
		return nil
	}
	return out
}

const offloadLead = "An earlier image was moved out of the visual context to keep this request small"

// offloadNote is placeholderFor; why: the image cannot be saved as Node
// names it.
func offloadNote(src offloadSource, mediaType, filename, dir string) (string, string) {
	if src.ok && src.url != "" {
		return fmt.Sprintf("[%s. It is at %s; open it again if you need to see it.]", offloadLead, src.url), ""
	}
	if src.ok && len(src.bytes) > 0 {
		if !strings.Contains(mediaType, "/") {
			mediaType = "image/png"
		}
		p, ok, err := attachments.Materialize(dir, src.bytes, filename, mediaType)
		if !ok {
			return "", "an offloaded image's file name"
		}
		if err == nil {
			return fmt.Sprintf("[%s. It is saved at %s; Read that file if you need to see it again.]", offloadLead, p), ""
		}
	}
	return "[" + offloadLead + ".]", ""
}

// offloadOldImages is offloadOldImages(messages, materializeAttachment into
// dir, at): the request with its oldest images, offloadedImageCount of them,
// put back as a note naming where each one is. Returns msgs itself when none
// go; why: Go cannot run it as Node does.
func offloadOldImages(msgs []ai.ModelMessage, dir string, at int) ([]ai.ModelMessage, string) {
	if at <= 0 {
		return msgs, ""
	}
	total := 0
	for _, m := range msgs {
		switch {
		case (m.Role == "user" || m.Role == "assistant") && m.HasParts():
			for _, p := range m.Parts {
				if offloadIsImage(p.Type, p.MediaType) {
					total++
				}
			}
		case m.Role == "tool" && m.HasParts():
			for _, p := range m.Parts {
				if p.Output == nil || p.Output.Type != "content" {
					continue
				}
				for _, c := range p.Output.Content {
					if offloadIsImage(c.Type, c.MediaType) {
						total++
					}
				}
			}
		}
	}
	n := offloadedImageCount(total, at)
	if n == 0 {
		return msgs, ""
	}
	remaining := n
	out := append([]ai.ModelMessage(nil), msgs...)
	for mi := range out {
		if remaining == 0 {
			break
		}
		m := &out[mi]
		if !m.HasParts() {
			continue
		}
		switch m.Role {
		case "user", "assistant":
			var parts []ai.ModelPart
			for j, p := range m.Parts {
				if remaining == 0 {
					break
				}
				if !offloadIsImage(p.Type, p.MediaType) {
					continue
				}
				remaining--
				note, why := offloadNote(offloadSourceOf(p.Data), p.MediaType, p.Filename, dir)
				if why != "" {
					return nil, why
				}
				if parts == nil {
					parts = append([]ai.ModelPart(nil), m.Parts...)
				}
				parts[j] = ai.ModelPart{Type: "text", Text: note}
			}
			if parts != nil {
				m.Parts = parts
			}
		case "tool":
			var parts []ai.ModelPart
			for j, p := range m.Parts {
				if remaining == 0 {
					break
				}
				if p.Output == nil || p.Output.Type != "content" {
					continue
				}
				var content []provider.ToolResultContent
				for k, c := range p.Output.Content {
					if remaining == 0 {
						break
					}
					if !offloadIsImage(c.Type, c.MediaType) {
						continue
					}
					remaining--
					src := offloadSourceOf(c.Data)
					if c.Type == "image-url" {
						src = offloadSourceString(c.URL)
					}
					note, why := offloadNote(src, c.MediaType, c.Filename, dir)
					if why != "" {
						return nil, why
					}
					if content == nil {
						content = append([]provider.ToolResultContent(nil), p.Output.Content...)
					}
					content[k] = provider.ToolResultContent{Type: "text", Text: note}
				}
				if content == nil {
					continue
				}
				if parts == nil {
					parts = append([]ai.ModelPart(nil), m.Parts...)
				}
				o := *p.Output
				o.Content = content
				parts[j].Output = &o
			}
			if parts != nil {
				m.Parts = parts
			}
		}
	}
	log.Printf("[imageOffload] %d of %d images sent as paths", n, total)
	return out, ""
}
