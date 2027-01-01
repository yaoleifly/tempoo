package workspaces

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// What a file on this disk is served with so that a client which already has it
// can ask "is mine still the one?" instead of taking all of it again (a phone
// that opens a finished download a second time; a video that goes on after a
// break). Node's twin is electron/file-validators.ts: same tag, same answers.

// fileTag is the ETag of a file: its size and the time it was last written, to
// the nanosecond. Empty when that time isn't known.
func fileTag(size int64, mod time.Time) string {
	if mod.IsZero() {
		return ""
	}
	return `"` + strconv.FormatInt(size, 16) + "-" + strconv.FormatInt(mod.UnixNano(), 16) + `"`
}

// setValidators says what the file is, and that a copy may be kept but must be
// asked about each time: without that a browser would guess how long it stays
// fresh from Last-Modified and show an old file.
func setValidators(h http.Header, size int64, mod time.Time) {
	if mod.IsZero() {
		return
	}
	h.Set("ETag", fileTag(size, mod))
	h.Set("Last-Modified", mod.UTC().Format(http.TimeFormat))
	h.Set("Cache-Control", "private, no-cache")
}

// notModified: the client's copy is the file as it is now.
func notModified(r *http.Request, size int64, mod time.Time) bool {
	if mod.IsZero() {
		return false
	}
	if given := r.Header.Values("If-None-Match"); len(given) > 0 {
		tag := fileTag(size, mod)
		for t := range strings.SplitSeq(strings.Join(given, ","), ",") {
			if t = strings.TrimSpace(t); t == "*" || strings.TrimPrefix(t, "W/") == tag {
				return true
			}
		}
		return false
	}
	since, err := http.ParseTime(r.Header.Get("If-Modified-Since"))
	return err == nil && !mod.Truncate(time.Second).After(since)
}

// rangeStands: the part asked for belongs to the file as it is now (If-Range).
// When it doesn't, the whole file is the answer. A file without a known time
// keeps answering the part, as before.
func rangeStands(r *http.Request, size int64, mod time.Time) bool {
	want := strings.TrimSpace(r.Header.Get("If-Range"))
	if want == "" || mod.IsZero() {
		return true
	}
	if strings.HasPrefix(want, `"`) || strings.HasPrefix(want, "W/") {
		return want == fileTag(size, mod)
	}
	at, err := http.ParseTime(want)
	return err == nil && mod.Truncate(time.Second).Equal(at)
}
