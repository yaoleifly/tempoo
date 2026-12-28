package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Secondary windows: the Gallery and the Lightbox (src/pages/GalleryWindow.tsx,
// LightboxWindow.tsx) read the gallery index; annotate-to-edit uploads the
// flattened PNG to the attachment cache.

// GwImage is a gallery image (GalleryImage / GalleryImageMeta). URL, when
// set, is the image itself; else GwGalleryImageURL resolves it by id.
type GwImage struct {
	ID          string   `json:"id"`
	MediaType   string   `json:"mediaType"`
	Filename    string   `json:"filename,omitempty"`
	ThreadID    string   `json:"threadId,omitempty"`
	ThreadTitle string   `json:"threadTitle,omitempty"`
	MessageID   string   `json:"messageId,omitempty"`
	PartIndex   *int     `json:"partIndex,omitempty"`
	CreatedAt   string   `json:"createdAt,omitempty"`
	URL         string   `json:"url,omitempty"`
	Width       *float64 `json:"width,omitempty"`
	Height      *float64 `json:"height,omitempty"`
	AspectRatio *float64 `json:"aspectRatio,omitempty"`
	FilePath    string   `json:"filePath,omitempty"`
	// MermaidSource switches annotate-to-edit into "rewrite the mermaid
	// code" mode (a rasterized diagram).
	MermaidSource string `json:"mermaidSource,omitempty"`
}

// GwGalleryPage is GET /api/gallery/images?limit&offset.
type GwGalleryPage struct {
	Images  []GwImage `json:"images"`
	Total   int       `json:"total"`
	HasMore bool      `json:"hasMore"`
}

// GwGalleryImages is one page of the gallery, newest first.
func (c *Client) GwGalleryImages(ctx context.Context, limit, offset int) (GwGalleryPage, error) {
	var out GwGalleryPage
	err := c.do(ctx, "GET", "/api/gallery/images?limit="+strconv.Itoa(limit)+"&offset="+strconv.Itoa(offset), nil, &out)
	return out, err
}

// GwGalleryImageURL is fetchImageUrl: GET /api/gallery/images/:id → url.
func (c *Client) GwGalleryImageURL(ctx context.Context, id string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	err := c.do(ctx, "GET", "/api/gallery/images/"+url.PathEscape(id), nil, &out)
	return out.URL, err
}

// GwGalleryRemove is DELETE /api/gallery/images/:id: the image leaves the
// Gallery; its conversation keeps it.
func (c *Client) GwGalleryRemove(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", "/api/gallery/images/"+url.PathEscape(id), nil, nil)
}

// GwGalleryClear is DELETE /api/gallery/images: every listed image leaves
// the Gallery; conversations keep theirs.
func (c *Client) GwGalleryClear(ctx context.Context) error {
	return c.do(ctx, "DELETE", "/api/gallery/images", nil, nil)
}

// GwUploaded is POST /api/attachments/image's answer, with the on-disk
// filePath the edit instruction names.
type GwUploaded struct {
	URL       string `json:"url"`
	MediaType string `json:"mediaType"`
	FilePath  string `json:"filePath"`
}

// GwUploadImage stores an image in the attachment / gallery cache.
func (c *Client) GwUploadImage(ctx context.Context, data []byte, mediaType string) (GwUploaded, error) {
	var out GwUploaded
	err := c.cmpRaw(ctx, "/api/attachments/image", data, map[string]string{"Content-Type": mediaType}, &out)
	return out, err
}

// GwFetch downloads an image URL (absolute, or a server path).
func (c *Client) GwFetch(ctx context.Context, u string) ([]byte, string, error) {
	if c == nil || c.HTTP == nil {
		return nil, "", fmt.Errorf("image server unavailable")
	}
	if strings.HasPrefix(u, "/") {
		u = c.Base + u
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.Own(u), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, "", &Error{Status: resp.StatusCode, Message: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	b, err := io.ReadAll(resp.Body)
	return b, resp.Header.Get("Content-Type"), err
}
