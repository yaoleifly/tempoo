package herdr

// POST /api/herdr/put (`alma herdr put`, a file placed into a pane's folder).
// Under ALMA_GO_HERDR=1 (s.Runtime != nil), Node skips mounting herdr routes,
// so Go handles the full single-shot and multipart put lifecycle locally or
// via herdr-core's file.read / file.write RPCs (mirroring electron/herdr/index.ts).
// When s.Runtime == nil, G23 preserves the Node-idle no-herdr fast path and
// defers active requests to Node.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	putRemoteInlineBytes = 4 * 1024 * 1024
	putRemoteMaxBytes    = machineWriteLimit
)

// put handles POST /api/herdr/put on the Go Herdr runtime (ALMA_GO_HERDR=1),
// or the G23 Node-idle no-herdr fast path when s.Runtime is nil.
func (s *Service) put(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Runtime == nil {
		if _, idle := s.idleReason(r.Context()); !idle {
			return httpx.ErrDefer
		}
		b, ok := b88Body(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		pane := ""
		if p, ok := b.Val("pane").(string); ok {
			pane = normalizePaneRef(jsTrim(p))
		}
		raw, isStr := b.Val("name").(string)
		name := uploadName(raw, isStr)
		_, data := b.Val("data").(string)
		if pane == "" || name == "" || !data {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane, name, data: base64}")
			return nil
		}
		rpcError(w, r, http.StatusNotFound, "pane_not_found", "pane "+pane+" is not open")
		return nil
	}

	b, ok := b88Body(r, body, over)
	if !ok {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane, name, data: base64}")
		return nil
	}
	pane := ""
	if p, ok := b.Val("pane").(string); ok {
		pane = normalizePaneRef(jsTrim(p))
	}
	rawName, isStr := b.Val("name").(string)
	name := uploadName(rawName, isStr)
	dataB64, hasData := b.Val("data").(string)
	if pane == "" || name == "" || !hasData {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {pane, name, data: base64}")
		return nil
	}
	ps := s.Runtime.PaneSession(pane)
	if ps == nil {
		rpcError(w, r, http.StatusNotFound, "pane_not_found", "pane "+pane+" is not open")
		return nil
	}

	rawBytes, err := decodePutBase64(dataB64)
	if err != nil {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "invalid base64 data")
		return nil
	}

	uploadVal, hasUpload := b.Get("upload")
	single := !hasUpload || uploadVal == nil
	id := ""
	offset := 0.0
	if single {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		id = "put-" + hex.EncodeToString(buf[:])
	} else {
		id, _ = uploadVal.(string)
		if offVal, hasOff := b.Get("offset"); hasOff {
			offset = jsonx.ToNumber(offVal)
		} else {
			offset = math.NaN()
		}
	}

	dataDir := s.dir()
	if dataDir == "" {
		dataDir = s.Runtime.o.DataDir
	}
	partFile, size, status, msg, err := appendPart(dataDir, id, offset, rawBytes, s.clock())
	if err != nil {
		rpcError(w, r, http.StatusInternalServerError, "write_failed", err.Error())
		return nil
	}
	if status != 0 {
		rpcError(w, r, status, "bad_part", msg)
		return nil
	}
	if !single && b.Val("done") != true {
		httpx.JSON(w, r, http.StatusOK, obj("received", float64(size)))
		return nil
	}

	cwd, _ := ps.Val("cwd").(string)
	machine := ""
	if s.Runtime.Sources != nil {
		if addr := s.Runtime.Sources.RemoteAddress(pane); addr != "" {
			machine = MachineOf(addr)
		}
	}
	to, _ := b.Val("to").(string)
	home := s.Runtime.o.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	coreCall := func(method string, params any, timeout time.Duration) (any, error) {
		if s.Runtime.CoreSource == nil || s.Runtime.CoreSource.client == nil {
			return nil, &RPCError{Code: "herdr_unavailable", Message: "herdr-core is not running"}
		}
		return s.Runtime.CoreSource.client.Call(method, params, timeout)
	}
	out, failStatus, failCode, failMsg := placePut(putOptions{
		file:     partFile,
		bytes:    size,
		name:     name,
		pane:     pane,
		to:       to,
		cwd:      cwd,
		machine:  machine,
		home:     home,
		coreCall: coreCall,
	})
	if failStatus != 0 {
		rpcError(w, r, failStatus, failCode, failMsg)
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

type putOptions struct {
	file     string
	bytes    int64
	name     string
	pane     string
	to       string
	cwd      string
	machine  string
	home     string
	coreCall func(method string, params any, timeout time.Duration) (any, error)
}

func decodePutBase64(s string) ([]byte, error) {
	cleaned := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	if cleaned == "" {
		return []byte{}, nil
	}
	if b, err := base64.StdEncoding.DecodeString(cleaned); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(cleaned, "="))
}

func placePut(o putOptions) (out *jsonx.Object, status int, code, message string) {
	drop := func() { _ = os.Remove(o.file) }
	to := strings.TrimSpace(o.to)
	ext := path.Ext(o.name)
	stem := o.name[:len(o.name)-len(ext)]
	nameAt := func(i int) string {
		if i == 0 {
			return o.name
		}
		return stem + " (" + decInt(int64(i)) + ")" + ext
	}

	if o.machine == "" {
		var dir string
		switch {
		case to == "~" || strings.HasPrefix(to, "~/"):
			dir = filepath.Join(o.home, filepath.FromSlash(strings.TrimPrefix(to, "~")))
			if dir == "" {
				dir = "."
			}
		case to != "" && filepath.IsAbs(to):
			dir = to
		case o.cwd != "":
			dir = filepath.Join(o.cwd, to)
		default:
			drop()
			return nil, http.StatusConflict, "no_folder", "herdr doesn't say which folder " + o.pane + " is in; pass an absolute folder with --to"
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			drop()
			return nil, http.StatusInternalServerError, "write_failed", err.Error()
		}
		i := 0
		for {
			if _, err := os.Stat(filepath.Join(dir, nameAt(i))); errors.Is(err, os.ErrNotExist) {
				break
			}
			i++
		}
		dest := filepath.Join(dir, nameAt(i))
		if err := os.Rename(o.file, dest); err != nil {
			if cerr := copyPutFileExcl(o.file, dest); cerr != nil {
				drop()
				return nil, http.StatusInternalServerError, "write_failed", cerr.Error()
			}
			drop()
		}
		_ = os.Chmod(dest, 0o644)
		return obj("path", dest, "bytes", float64(o.bytes)), 0, "", ""
	}

	// Remote herdr-core machine: POSIX paths, placed via file.write for small
	// files and chunked machine.exec stdin for larger ones (up to 512 MiB).
	var dir string
	switch {
	case to == "~" || strings.HasPrefix(to, "~/"):
		sub := strings.TrimPrefix(to, "~")
		sub = strings.TrimPrefix(sub, "/")
		dir = path.Join("", sub)
		if dir == "" {
			dir = "."
		}
	case to != "" && path.IsAbs(to):
		dir = to
	case o.cwd != "":
		dir = path.Join(o.cwd, to)
	default:
		drop()
		return nil, http.StatusConflict, "no_folder", "herdr doesn't say which folder " + o.pane + " is in; pass an absolute folder with --to"
	}
	if o.bytes > putRemoteMaxBytes {
		drop()
		return nil, http.StatusRequestEntityTooLarge, "too_large", o.pane + " is on " + o.machine + ", which takes a file of at most 512 MB"
	}
	i := 0
	for i < 50 {
		candidate := path.Join(dir, nameAt(i))
		_, err := o.coreCall("file.read", obj("on", o.machine, "path", candidate, "limit", 1.0), 15*time.Second)
		if err != nil {
			if re, ok := asRPCError(err); ok && re.Code == "not_found" {
				break
			}
		}
		i++
	}
	dest := path.Join(dir, nameAt(i))
	if o.bytes <= putRemoteInlineBytes {
		raw, err := os.ReadFile(o.file)
		drop()
		if err != nil {
			return nil, http.StatusInternalServerError, "write_failed", err.Error()
		}
		res, err := o.coreCall("file.write", obj("on", o.machine, "path", dest, "data", base64.StdEncoding.EncodeToString(raw)), 60*time.Second)
		if err != nil {
			if re, ok := asRPCError(err); ok {
				return nil, http.StatusBadGateway, re.Code, re.Message
			}
			return nil, http.StatusInternalServerError, "write_failed", err.Error()
		}
		outPath := dest
		if ro, ok := jsonx.AsObject(res); ok {
			if p, ok := ro.Val("path").(string); ok && p != "" {
				outPath = p
			}
		}
		return obj("path", outPath, "bytes", float64(o.bytes), "machine", o.machine), 0, "", ""
	}
	f, err := os.Open(o.file)
	if err != nil {
		drop()
		return nil, http.StatusInternalServerError, "write_failed", err.Error()
	}
	outPath, err := writeRemoteMachineFile(o.coreCall, o.machine, dest, "", "644", f)
	_ = f.Close()
	drop()
	if err != nil {
		if re, ok := asRPCError(err); ok {
			return nil, http.StatusBadGateway, re.Code, re.Message
		}
		return nil, http.StatusInternalServerError, "write_failed", err.Error()
	}
	return obj("path", outPath, "bytes", float64(o.bytes), "machine", o.machine), 0, "", ""
}

func copyPutFileExcl(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}
