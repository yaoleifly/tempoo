package webfiles

import (
	"io"
	"log"
	"net/http"
	"sync"
	"syscall/js"
	"time"
)

// Arrived is called, off the UI's goroutine, when a file somebody asked
// for has come, or a font of the page's: what was drawn without it is to be
// drawn again. Set before the first window.
var Arrived = func() {}

// retry is how long after a failed fetch the next one may start.
const retry = 5 * time.Second

// File is one of Paths.
type File struct {
	name string

	mu     sync.Mutex
	data   []byte
	coming chan struct{} // closed when the fetch that runs ends
	failed time.Time
}

func New(name string) *File { return &File{name: name} }

// URL is where the page finds the file name, "" when it has none.
func URL(name string) string {
	files := js.Global().Get("almaFiles")
	if files.Type() != js.TypeObject {
		return ""
	}
	u := files.Get(name)
	if u.Type() != js.TypeString {
		return ""
	}
	doc := js.Global().Get("document")
	return js.Global().Get("URL").New(u.String(), doc.Get("baseURI")).Get("href").String()
}

// Bytes returns the file, or nil while it is not here yet: then its fetch
// starts, and Arrived tells its end. Never waits, so a view may call it.
func (f *File) Bytes() []byte {
	b, _ := f.get()
	return b
}

// Wait returns the file once it is here, nil when it could not be fetched.
// Not for the UI's goroutine, which the browser's events wait for.
func (f *File) Wait() []byte {
	b, coming := f.get()
	if b != nil || coming == nil {
		return b
	}
	<-coming
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data
}

func (f *File) get() ([]byte, chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.data != nil || f.coming != nil {
		return f.data, f.coming
	}
	if !f.failed.IsZero() && time.Since(f.failed) < retry {
		return nil, nil
	}
	coming := make(chan struct{})
	f.coming = coming
	go func() {
		b, err := fetch(URL(f.name))
		f.mu.Lock()
		f.data, f.coming, f.failed = b, nil, time.Time{}
		if err != nil {
			f.failed = time.Now()
			log.Printf("[webfiles] %s: %v", f.name, err)
		}
		f.mu.Unlock()
		close(coming)
		if err == nil {
			Arrived()
		}
	}()
	return nil, coming
}

func fetch(url string) ([]byte, error) {
	if url == "" {
		return nil, errMissing
	}
	res, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &http.ProtocolError{ErrorString: res.Status}
	}
	b, err := io.ReadAll(res.Body)
	if err == nil && len(b) == 0 {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

type missing struct{}

func (missing) Error() string { return "the page does not list it" }

var errMissing = missing{}
