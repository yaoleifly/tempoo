package app

import (
	"mime"
	"testing"
)

// A pasted non-image file is sent as a text part holding its absolute path
// (cmpParts); the sent bubble shows that part as a file card by name, not
// the raw path.
func TestMzAttachedPathFromComposer(t *testing.T) {
	for _, path := range []string{
		"/Users/me/Downloads/My Report.pdf",
		"/Users/me/notes.md",
		"/Users/me/Desktop/logo.svg", // an SVG is source, not a picture (Discord: fyqiao)
		"/home/me/Makefile",
		`C:\Users\me\Documents\book.docx`,
		"D:/data/sheet.xlsx",
		`\\server\share\deck.pptx`,
	} {
		parts := cmpParts("summarize this", []*cmpAtt{{name: msgBasename(path), mediaType: cmpMediaType(path), filePath: path}})
		if len(parts) != 2 || parts[1].Type != "text" || parts[1].Text != path {
			t.Fatalf("cmpParts(%q) = %+v, want the path as its own text part for the model", path, parts)
		}
		got, ok := mzAttachedPath(parts[1].Text)
		if !ok || got != path {
			t.Errorf("mzAttachedPath(%q) = %q, %v; want a file chip", path, got, ok)
		}
		if _, chip := mzAttachedPath(parts[0].Text); chip {
			t.Errorf("the typed text %q became a chip", parts[0].Text)
		}
	}
}

func TestMzAttachedPathLeavesTextAlone(t *testing.T) {
	for _, text := range []string{
		"",
		"/",
		"/compact",
		"/usr/local/",
		"hello /Users/me/a.pdf",
		"/Users/me/a.pdf is broken",
		"/Users/me/a.pdf\n/Users/me/b.pdf",
		"https://example.com/a/b.pdf",
		"relative/path/a.pdf",
		"<appshot>/Users/me/a.png</appshot>",
	} {
		if got, ok := mzAttachedPath(text); ok {
			t.Errorf("mzAttachedPath(%q) = %q; want plain text", text, got)
		}
	}
}

func TestCmpBitmapLeavesSVGAsDocument(t *testing.T) {
	if mt := cmpMediaType("logo.svg"); mt != "image/svg+xml" || cmpBitmap(mt) {
		t.Fatalf("logo.svg: %q bitmap=%v", mt, cmpBitmap(mt))
	}
	// Windows' registry may call it anything (X: @JcPu121734).
	if err := mime.AddExtensionType(".svg", "image/svg"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mime.AddExtensionType(".svg", "image/svg+xml") })
	for _, n := range []string{"logo.svg", "LOGO.SVG", "logo.svgz"} {
		if mt := cmpMediaType(n); mt != "image/svg+xml" {
			t.Errorf("%s: %q", n, mt)
		}
	}
	for _, mt := range []string{"image/svg", "image/svg-xml", "image/svg+xml"} {
		if cmpBitmap(mt) {
			t.Errorf("%s is compressed as an image", mt)
		}
	}
	for _, n := range []string{"a.png", "b.JPG", "c.webp", "d.heic"} {
		if !cmpBitmap(cmpMediaType(n)) {
			t.Errorf("%s is no longer compressed as an image", n)
		}
	}
}
