package app

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"time"
)

// Small files the app itself shows (the welcome film, its music, avatars),
// fetched beside each other: none waits for another one's network, and none
// waits forever (#720, postmortem 741).

const (
	// mediaStall is how long a download may bring nothing before it is given
	// up, connecting included. It isn't a limit on the whole download: 5 MB
	// over a slow line may take minutes and still be fine.
	mediaStall = 30 * time.Second
	// mediaPartOld is when an unfinished file left by a quit app is swept.
	mediaPartOld = time.Hour

	avatarTimeout = 10 * time.Second
	avatarMax     = 2 << 20
)

var errMediaStalled = errors.New("the download brought nothing for too long")

// cvMediaFile fetches url once into the cache, and returns its path.
func cvMediaFile(url string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return mediaFile(filepath.Join(dir, "alma", "media"), url, mediaStall)
}

func mediaFile(dir, url string, stall time.Duration) (string, error) {
	p := filepath.Join(dir, mediaSum(url)+path.Ext(url))
	if mediaKept(p) {
		return p, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if left, err := filepath.Glob(p + ".*part"); err == nil {
		for _, old := range left {
			if fi, err := os.Stat(old); err == nil && time.Since(fi.ModTime()) > mediaPartOld {
				os.Remove(old)
			}
		}
	}
	f, err := os.CreateTemp(dir, filepath.Base(p)+".*.part")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	err = mediaFetch(f, url, stall)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), p); err != nil && !mediaKept(p) {
		// On Windows the file another ask put there first may be playing.
		return "", err
	}
	return p, nil
}

func mediaSum(url string) string {
	sum := sha1.Sum([]byte(url))
	return hex.EncodeToString(sum[:8])
}

func mediaKept(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}

// mediaFetch copies url to w, and gives up once nothing came for stall.
func mediaFetch(w io.Writer, url string, stall time.Duration) error {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	quiet := time.AfterFunc(stall, func() { cancel(errMediaStalled) })
	defer quiet.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return os.ErrNotExist
	}
	buf := make([]byte, 64<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			quiet.Reset(stall)
			if _, err := w.Write(buf[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.Join(err, context.Cause(ctx))
		}
	}
}

// avatarBytes is the picture at url: at most avatarMax, within timeout. It
// answers nil for everything else, and the initials are drawn instead.
func avatarBytes(url string, timeout time.Duration) []byte {
	resp, err := (&http.Client{Timeout: timeout}).Get(url)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, avatarMax+1))
	if err != nil || len(b) > avatarMax {
		return nil
	}
	return b
}

func gravatarURL(hash string, px int) string {
	return fmt.Sprintf("https://gravatar.com/avatar/%s?s=%d&d=404", hash, px)
}
