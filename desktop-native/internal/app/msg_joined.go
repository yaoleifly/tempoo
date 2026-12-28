package app

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A long picture goes out as overlapping parts (d1_image_slices.go), which
// the model reads one after another. A person sent one picture, and sees
// one: the server lays the parts over each other again (server-go's
// gallery/joined.go) and the message shows what it answers.

// msgCutPic is a run of parts that are one picture.
type msgCutPic struct {
	first, n int // the parts it is made of
	url      string
	name     string // what the picture was called before it was cut
}

const galleryCachePath = "/api/gallery/cache/"

// msgJoinAt is the cut picture that parts[k] belongs to.
func msgJoinAt(parts []api.Part, k int) (msgCutPic, bool) {
	at := func(k int) (base string, i, n int, dir, file string) {
		if k < 0 || k >= len(parts) || parts[k].Type != "file" {
			return
		}
		m := w4SliceRe.FindStringSubmatch(parts[k].Filename)
		cut := strings.Index(parts[k].URL, galleryCachePath)
		if m == nil || cut < 0 {
			return
		}
		cut += len(galleryCachePath)
		file = parts[k].URL[cut:]
		if file == "" || strings.ContainsAny(file, "/?#%,") {
			return
		}
		i, _ = strconv.Atoi(m[2])
		n, _ = strconv.Atoi(m[3])
		return m[1], i, n, parts[k].URL[:cut], file
	}
	base, i, n, dir, _ := at(k)
	if n < 2 || n > d1SliceMax || i < 1 || i > n {
		return msgCutPic{}, false
	}
	start := k - (i - 1)
	var files []string
	for j := range n {
		b, ji, jn, d, f := at(start + j)
		if b != base || ji != j+1 || jn != n || d != dir {
			return msgCutPic{}, false
		}
		files = append(files, f)
	}
	return msgCutPic{first: start, n: n, url: dir + "joined/" + strings.Join(files, ","), name: base + filepath.Ext(files[0])}, true
}

// msgShown is the picture parts[k] shows: its own, or the whole one it was
// cut from, which the first of its parts shows for all of them (draw is
// false for the others). A server that can't put them together — one from
// before it could, or parts that don't fit — has no such picture, and then
// each part shows itself, as they always did.
func (a *App) msgShown(parts []api.Part, k int) (u, name string, draw bool) {
	pt := &parts[k]
	j, ok := msgJoinAt(parts, k)
	if !ok {
		return pt.URL, pt.Filename, true
	}
	if a.msgPic(j.url).failed {
		return pt.URL, pt.Filename, true
	}
	return j.url, j.name, k == j.first
}
