package app

import (
	"embed"

	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/webfiles"
)

// The app's big files on the web, fetched when something first needs them:
// inside the page's WebAssembly every visit waited for them.
var (
	twemojiFile  = webfiles.New("twemoji.bin")
	cjdictFile   = webfiles.New("cjdict.bin")
	mermaidFile  = webfiles.New("beautiful-mermaid.bin")
	testClipFile = webfiles.New("test-zh.wav")
)

// Left out: a page has no web views, which show what these are for
// (the previews of artifacts, the live coding engine), nor window captures
// to lay on a background.
var gwcAssets, apAssets, gwlFS embed.FS

// Asked for while a view is built: nil, and drawn again once they are here.
func polTwArchive() []byte { return twemojiFile.Bytes() }
func z6wCJDictGz() []byte  { return cjdictFile.Bytes() }

// WebFileArrived draws again what was drawn without a file that has come
// (webfiles.Arrived): emoji in the text of messages, and code.
func (a *App) WebFileArrived() {
	markdown.Reread()
	a.update(func() {})
}

// Asked for off the UI's goroutine, which can wait.
func m2BmBundle() []byte     { return mermaidFile.Wait() }
func speechTestClip() []byte { return testClipFile.Wait() }
