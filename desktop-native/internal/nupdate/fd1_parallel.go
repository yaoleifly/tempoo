package nupdate

// Parallel ranged downloads (Discord: Freedom). An update crossing a slow
// link — mainland China to the CDN runs at 50–200 KB/s a connection —
// went down one connection, so 250 MB took the better part of an hour and
// a minute without data started it all over. Now a download of
// pdMinSize or more is cut into pdSegment pieces that pdWorkers
// connections fetch at once (links like that throttle each flow, not the
// sum), each piece written where it belongs, and a piece whose connection
// breaks or goes quiet for pdSegStall is asked for again from the byte it
// reached: a hiccup costs seconds, not the download. The differential
// download (c3_differential.go) fetches its ranges the same way. The whole
// file is still checked against the feed's sha512.
//
// A server that answers a ranged request with the whole file (200) makes
// the full download fall back to one plain stream.

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	pdSegment  int64 = 4 << 20
	pdWorkers        = 12 // connections: a throttled link gives each its own share (pd_flows.go)
	pdMinSize  int64 = 16 << 20
	pdRetries        = 5
	pdSegStall       = 30 * time.Second
	pdBackoff        = time.Second
)

// errPDNoRanges is a server that ignores Range.
var errPDNoRanges = errors.New("nupdate: the server does not serve ranges")

// pdJob is bytes [from, end) of the remote file, written at offset at.
type pdJob struct{ from, end, at int64 }

// pdRun fetches jobs over pdWorkers connections into f. tick gets the bytes
// as they land, from any goroutine (pdRun serializes the calls).
func (u *Updater) pdRun(ctx context.Context, raw string, f io.WriterAt, jobs []pdJob, tick func(n int64)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var mu sync.Mutex
	report := func(n int64) {
		if tick != nil {
			mu.Lock()
			tick(n)
			mu.Unlock()
		}
	}
	c, closeFlows := pdFlows(u.client())
	defer closeFlows()
	next := atomic.Int64{}
	var wg sync.WaitGroup
	workers := min(pdWorkers, len(jobs))
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := next.Add(1) - 1
				if i >= int64(len(jobs)) || ctx.Err() != nil {
					return
				}
				if err := u.pdJob(ctx, c, raw, f, jobs[i], report); err != nil {
					cancel(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return ctx.Err()
}

// pdJob fetches one job, asking again from the byte it reached when the
// connection breaks or goes quiet.
func (u *Updater) pdJob(ctx context.Context, c *http.Client, raw string, f io.WriterAt, j pdJob, report func(int64)) error {
	var got int64
	var lastErr error
	for attempt := 0; attempt <= pdRetries; attempt++ {
		if attempt > 0 {
			log.Printf("updater: range %d-%d: %v; asking again from %d (%d/%d)", j.from, j.end-1, lastErr, j.from+got, attempt, pdRetries)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pdBackoff << (attempt - 1)):
			}
		}
		n, err := u.pdFetch(ctx, c, raw, j.from+got, j.end, f, j.at+got, report)
		got += n
		if err == nil {
			return nil
		}
		if ctx.Err() != nil || errors.Is(err, errPDNoRanges) {
			return err
		}
		if n > 0 {
			attempt = 0 // it moved: the count is for tries in a row that got nothing
		}
		lastErr = err
	}
	return lastErr
}

// pdFetch writes bytes [from, end) of raw at offset at, until done, an
// error, or pdSegStall without a byte.
func (u *Updater) pdFetch(ctx context.Context, c *http.Client, raw string, from, end int64, f io.WriterAt, at int64, report func(int64)) (int64, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	errQuiet := fmt.Errorf("no data for %v", pdSegStall)
	idle := time.AfterFunc(pdSegStall, func() { cancel(errQuiet) })
	defer idle.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, end-1))
	resp, err := c.Do(req)
	if err != nil {
		return 0, pdCause(ctx, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		return 0, errPDNoRanges
	default:
		return 0, fmt.Errorf("range request: %s", resp.Status)
	}
	if cr := resp.Header.Get("Content-Range"); !strings.HasPrefix(cr, fmt.Sprintf("bytes %d-%d/", from, end-1)) {
		return 0, fmt.Errorf("range request: Content-Range %q", cr)
	}
	want := end - from
	var n int64
	buf := make([]byte, 128<<10)
	for n < want {
		k, rerr := resp.Body.Read(buf[:min(int64(len(buf)), want-n)])
		if k > 0 {
			idle.Reset(pdSegStall)
			if _, err := f.WriteAt(buf[:k], at+n); err != nil {
				return n, err
			}
			n += int64(k)
			report(int64(k))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return n, pdCause(ctx, rerr)
		}
	}
	if n != want {
		return n, fmt.Errorf("range request: %d of %d bytes", n, want)
	}
	return n, nil
}

func pdCause(ctx context.Context, err error) error {
	if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) {
		return c
	}
	return err
}

// pdDownload is the full download in parallel pieces. errPDNoRanges means
// the caller streams it instead.
func (u *Updater) pdDownload(ctx context.Context, up *Update, dst string, progress func(done, total int64)) error {
	size := up.File.Size
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		return err
	}
	var jobs []pdJob
	for from := int64(0); from < size; from += pdSegment {
		end := min(from+pdSegment, size)
		jobs = append(jobs, pdJob{from: from, end: end, at: from})
	}
	var done int64
	if progress != nil {
		progress(0, size)
	}
	if err := u.pdRun(ctx, up.URL, f, jobs, func(n int64) {
		done += n
		if progress != nil {
			progress(min(done, size), size)
		}
	}); err != nil {
		return err
	}
	if err := pdCheckSHA512(f, up.File.SHA512); err != nil {
		return err
	}
	return f.Close()
}

// pdCheckSHA512 hashes f from the start against the feed's digest.
func pdCheckSHA512(f *os.File, want string) error {
	h := sha512.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, 1<<62)); err != nil {
		return err
	}
	if got := base64.StdEncoding.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("nupdate: sha512 mismatch: got %s, the feed says %s", got, want)
	}
	return nil
}
