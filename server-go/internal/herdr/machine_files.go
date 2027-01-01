package herdr

// GET / HEAD /api/herdr/machine/list and /api/herdr/machine/read (index.ts):
// the folders and files of another of hc's machines (`hc machine add`), read
// there through machine.exec, for the dock of a chat whose pane runs on it
// and for inline/sidebar media playback. Files are read in 4 MiB chunks (within
// herdr-core's 8 MiB MAX_STDOUT) with HTTP Range / 206 Partial Content, HEAD,
// and real MIME Content-Type so videos and large files stream cleanly up to
// 512 MiB (Discord: yuan2514).

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
)

const (
	// machineReadMax is the legacy single-exec ceiling kept for MachineReadScript callers.
	machineReadMax = 8 << 20
	// machineReadLimit is the largest file /api/herdr/machine/read serves (matches sentLimit).
	machineReadLimit int64 = 512 << 20
	// machineReadChunk is how much one machine.exec call reads (half of hc's 8 MiB MAX_STDOUT).
	machineReadChunk int64 = 4 << 20
	// machineWriteChunk is how much one machine.exec stdin write sends (half of hc's 8 MiB MAX_STDIN).
	machineWriteChunk = 4 << 20
	// machineWriteLimit is the largest file written to an hc machine in chunks.
	machineWriteLimit int64 = 512 << 20
)

// machineMediaTypes overrides sendTypes where browsers/AVFoundation need exact
// media types (e.g. sendTypes maps ".mp4" to "application/mp4", which WebKit's
// <video> rejects without a .mp4 path extension).
var machineMediaTypes = map[string]string{
	".mp4":  "video/mp4",
	".m4v":  "video/x-m4v",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".ogv":  "video/ogg",
	".mkv":  "video/x-matroska",
	".avi":  "video/x-msvideo",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".flac": "audio/flac",
	".aac":  "audio/aac",
	".opus": "audio/opus",
	".pdf":  "application/pdf",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".avif": "image/avif",
	".bmp":  "image/bmp",
	".ico":  "image/x-icon",
	".heic": "image/heic",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".zip":  "application/zip",
}

func machineContentType(p string) string {
	ext := strings.ToLower(extname(p))
	if ct := machineMediaTypes[ext]; ct != "" {
		return ct
	}
	if ct := sendTypes[ext]; ct != "" {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// MachineListScript lists dir's entries, NUL-separated, each "d/" or "f/"
// then the name; exit 3 when dir can't be entered.
func MachineListScript(dir string) string {
	return "cd -- " + machineShq(dir) + " 2>/dev/null || exit 3\n" +
		"for f in * .[!.]* ..?*; do\n" +
		"  [ -e \"$f\" ] || [ -L \"$f\" ] || continue\n" +
		"  if [ -d \"$f\" ]; then printf 'd/%s\\0' \"$f\"; else printf 'f/%s\\0' \"$f\"; fi\n" +
		"done | head -c 1048576\n"
}

// MachineReadScript prints file p; exit 3 when it is not a file, 4 when it
// is larger than max.
func MachineReadScript(p string, max int) string {
	f := machineShq(p)
	return "[ -f " + f + " ] || exit 3\n" +
		"n=$(wc -c < " + f + " | tr -d ' ')\n" +
		"[ \"$n\" -le " + strconv.Itoa(max) + " ] || exit 4\n" +
		"cat -- " + f + "\n"
}

// machineStatLine prints "<size> <mark>\n" for the file quoted as f, and
// leaves the size in $n. The mark is what stat says of the file's identity
// and last write (GNU and BusyBox, then BSD): it only has to differ once the
// file does. It is empty where neither stat works. It is taken before any
// byte is read, so a file written meanwhile never passes for the one sent.
func machineStatLine(f string) string {
	return "m=$(stat -c '%i %Y %y' -- " + f + " 2>/dev/null || stat -f '%i %Fm' -- " + f + " 2>/dev/null)\n" +
		"n=$(wc -c < " + f + " | tr -d ' \\t\\r\\n')\n" +
		"printf '%s %s\\n' \"$n\" \"$m\"\n"
}

// MachineStatScript prints file p's "<size> <mark>\n"; exit 3 when it is not a regular file.
func MachineStatScript(p string) string {
	f := machineShq(p)
	return "[ -f " + f + " ] || exit 3\n" + machineStatLine(f)
}

// MachineStatRangeScript prints "<size> <mark>\n" followed by up to length bytes of p
// starting at offset. Exit 3 when p is not a regular file; exit 5 when offset > 0
// is at or past EOF (still printing that line first for 416 Content-Range).
func MachineStatRangeScript(p string, offset, length int64) string {
	f := machineShq(p)
	var b strings.Builder
	b.WriteString("[ -f " + f + " ] || exit 3\n")
	b.WriteString(machineStatLine(f))
	if offset > 0 {
		b.WriteString("[ \"$n\" -gt " + strconv.FormatInt(offset, 10) + " ] || exit 5\n")
	} else {
		b.WriteString("[ \"$n\" -gt 0 ] || exit 0\n")
	}
	if length <= 0 {
		return b.String()
	}
	if offset == 0 {
		b.WriteString("head -c " + strconv.FormatInt(length, 10) + " < " + f + "\n")
	} else {
		b.WriteString("tail -c +" + strconv.FormatInt(offset+1, 10) + " < " + f + " | head -c " + strconv.FormatInt(length, 10) + "\n")
	}
	return b.String()
}

// MachineRangeScript prints up to length bytes of p starting at offset; exit 3
// when p is not a regular file.
func MachineRangeScript(p string, offset, length int64) string {
	f := machineShq(p)
	if length <= 0 {
		return "[ -f " + f + " ] || exit 3\n"
	}
	if offset <= 0 {
		return "[ -f " + f + " ] || exit 3\nhead -c " + strconv.FormatInt(length, 10) + " < " + f + "\n"
	}
	return "[ -f " + f + " ] || exit 3\ntail -c +" + strconv.FormatInt(offset+1, 10) + " < " + f + " | head -c " + strconv.FormatInt(length, 10) + "\n"
}

// parseMachineStatOut reads what the scripts above print: the size, the
// file's ETag ("" when the machine gave no mark), and the bytes after the line.
func parseMachineStatOut(out []byte) (size int64, tag string, body []byte, ok bool) {
	nl := bytes.IndexByte(out, '\n')
	head := out
	if nl >= 0 {
		head = out[:nl]
		body = out[nl+1:]
	}
	num, mark, _ := strings.Cut(strings.TrimSpace(string(head)), " ")
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n < 0 {
		return 0, "", nil, false
	}
	if mark = strings.TrimSpace(mark); mark != "" {
		sum := sha256.Sum256([]byte(num + " " + mark))
		tag = `"` + hex.EncodeToString(sum[:16]) + `"`
	}
	return n, tag, body, true
}

// machineTagIn reports whether an If-None-Match header names tag.
func machineTagIn(header, tag string) bool {
	if tag == "" {
		return false
	}
	for _, v := range strings.Split(header, ",") {
		if v = strings.TrimSpace(v); v == "*" || strings.TrimPrefix(v, "W/") == tag {
			return true
		}
	}
	return false
}

type machineRangeMode int

const (
	machineRangeNone machineRangeMode = iota
	machineRangeSpan
	machineRangeSuffix
	machineRangeInvalid
)

type machineByteRange struct {
	mode   machineRangeMode
	start  int64
	end    int64
	hasEnd bool
	suffix int64
}

func parseMachineByteRange(hdr string) machineByteRange {
	hdr = strings.TrimSpace(hdr)
	if hdr == "" {
		return machineByteRange{mode: machineRangeNone}
	}
	if len(hdr) < 6 || !strings.EqualFold(hdr[:6], "bytes=") {
		return machineByteRange{mode: machineRangeNone}
	}
	spec := strings.TrimSpace(hdr[6:])
	if strings.Contains(spec, ",") {
		return machineByteRange{mode: machineRangeNone}
	}
	loStr, hiStr, ok := strings.Cut(spec, "-")
	if !ok {
		return machineByteRange{mode: machineRangeInvalid}
	}
	loStr, hiStr = strings.TrimSpace(loStr), strings.TrimSpace(hiStr)
	if loStr == "" && hiStr == "" {
		return machineByteRange{mode: machineRangeInvalid}
	}
	if loStr == "" {
		suf, err := strconv.ParseInt(hiStr, 10, 64)
		if err != nil || suf <= 0 {
			return machineByteRange{mode: machineRangeInvalid}
		}
		return machineByteRange{mode: machineRangeSuffix, suffix: suf}
	}
	start, err := strconv.ParseInt(loStr, 10, 64)
	if err != nil || start < 0 {
		return machineByteRange{mode: machineRangeInvalid}
	}
	if hiStr == "" {
		return machineByteRange{mode: machineRangeSpan, start: start}
	}
	end, err := strconv.ParseInt(hiStr, 10, 64)
	if err != nil || end < start {
		return machineByteRange{mode: machineRangeInvalid}
	}
	return machineByteRange{mode: machineRangeSpan, start: start, end: end, hasEnd: true}
}

func resolveMachineByteRange(spec machineByteRange, totalSize int64) (start, end int64, partial, ok bool) {
	switch spec.mode {
	case machineRangeNone:
		return 0, totalSize - 1, false, true
	case machineRangeInvalid:
		return 0, 0, false, false
	case machineRangeSuffix:
		if totalSize <= 0 {
			return 0, 0, false, false
		}
		start = totalSize - spec.suffix
		if start < 0 {
			start = 0
		}
		return start, totalSize - 1, true, true
	case machineRangeSpan:
		if totalSize <= 0 || spec.start >= totalSize {
			return 0, 0, false, false
		}
		end = totalSize - 1
		if spec.hasEnd && spec.end < end {
			end = spec.end
		}
		return spec.start, end, true, true
	default:
		return 0, totalSize - 1, false, true
	}
}

// MachineEntry is one entry of a machine's folder.
type MachineEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

// ParseMachineList reads MachineListScript's output: folders first, then
// files, each by name.
func ParseMachineList(out []byte) []MachineEntry {
	list := []MachineEntry{}
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) < 3 || rec[1] != '/' {
			continue
		}
		list = append(list, MachineEntry{Name: string(rec[2:]), Dir: rec[0] == 'd'})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Dir != list[j].Dir {
			return list[i].Dir
		}
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
	return list
}

func (s *Service) machineArgs(w http.ResponseWriter, r *http.Request, key string) (MachineExec, string, string, bool) {
	q := r.URL.Query()
	machine, p := q.Get("machine"), q.Get(key)
	if machine == "" || !path.IsAbs(p) {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "machine and an absolute "+key+" are required")
		return nil, "", "", false
	}
	exec := s.Runtime.Router.machineExec()
	if exec == nil {
		rpcError(w, r, http.StatusServiceUnavailable, "unavailable", "herdr-core is not running")
		return nil, "", "", false
	}
	return exec, machine, p, true
}

func (s *Service) machineList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	exec, machine, dir, ok := s.machineArgs(w, r, "dir")
	if !ok {
		return nil
	}
	res, err := exec(machine, MachineListScript(dir), 20)
	switch {
	case err != nil:
		rpcError(w, r, http.StatusBadGateway, "unavailable", err.Error())
	case res.Code == 3:
		rpcError(w, r, http.StatusNotFound, "not_found", "no such folder")
	default:
		httpx.JSON(w, r, http.StatusOK, map[string]any{"entries": ParseMachineList(res.Stdout)})
	}
	return nil
}

func (s *Service) machineRead(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	exec, machine, p, ok := s.machineArgs(w, r, "path")
	if !ok {
		return nil
	}
	s.serveMachineFile(w, r, exec, machine, p)
	return nil
}

func writeRangeNotSatisfiable(w http.ResponseWriter, totalSize int64) {
	h := w.Header()
	httpx.Common(h)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Range", "bytes */"+strconv.FormatInt(totalSize, 10))
	w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
}

// serveMachineFile answers with file p of a machine, or a range of it. Its
// ETag lets who has the file already (the phones keep what they fetched, a
// web view its cache) ask whether it changed instead of fetching it again:
// If-None-Match is answered from the stat alone, 304 with nothing read.
func (s *Service) serveMachineFile(w http.ResponseWriter, r *http.Request, exec MachineExec, machine, p string) {
	spec := parseMachineByteRange(r.Header.Get("Range"))
	ct := machineContentType(p)

	ifNone, ifRange := r.Header.Get("If-None-Match"), r.Header.Get("If-Range")
	if r.Method == http.MethodHead || ifNone != "" || ifRange != "" && spec.mode != machineRangeNone ||
		spec.mode == machineRangeInvalid || spec.mode == machineRangeSuffix {
		res, err := exec(machine, MachineStatScript(p), 30)
		switch {
		case err != nil:
			rpcError(w, r, http.StatusBadGateway, "unavailable", err.Error())
			return
		case res.Code == 3:
			rpcError(w, r, http.StatusNotFound, "not_found", "no such file")
			return
		case res.Code != 0:
			rpcError(w, r, http.StatusBadGateway, "unavailable", "could not read the file")
			return
		}
		totalSize, tag, _, ok := parseMachineStatOut(res.Stdout)
		if !ok {
			rpcError(w, r, http.StatusBadGateway, "unavailable", "could not read the file")
			return
		}
		if machineTagIn(ifNone, tag) {
			h := w.Header()
			httpx.Common(h)
			h.Set("ETag", tag)
			h.Set("Cache-Control", "private, no-cache")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if ifRange != "" && ifRange != tag { // another file by now: all of it
			spec = machineByteRange{mode: machineRangeNone}
		}
		if totalSize > machineReadLimit {
			rpcError(w, r, http.StatusRequestEntityTooLarge, "too_large", "the file is too large")
			return
		}
		start, end, partial, ok := resolveMachineByteRange(spec, totalSize)
		if !ok {
			writeRangeNotSatisfiable(w, totalSize)
			return
		}
		length := int64(0)
		if end >= start {
			length = end - start + 1
		}
		if r.Method == http.MethodHead {
			h := w.Header()
			httpx.Common(h)
			h.Set("Content-Type", ct)
			h.Set("Accept-Ranges", "bytes")
			h.Set("Cache-Control", "private, no-cache")
			setMachineTag(h, tag)
			h.Set("Content-Length", strconv.FormatInt(length, 10))
			if partial {
				h.Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(totalSize, 10))
				w.WriteHeader(http.StatusPartialContent)
			} else {
				w.WriteHeader(http.StatusOK)
			}
			return
		}
		if length == 0 {
			s.streamMachineBody(w, r, exec, machine, p, ct, tag, totalSize, start, end, partial, nil)
			return
		}
		// Fetch the first chunk before writing response headers.
		firstWant := min(machineReadChunk, length)
		cres, err := exec(machine, MachineRangeScript(p, start, firstWant), 60)
		switch {
		case err != nil:
			rpcError(w, r, http.StatusBadGateway, "unavailable", err.Error())
			return
		case cres.Code == 3:
			rpcError(w, r, http.StatusNotFound, "not_found", "no such file")
			return
		case cres.Code != 0:
			rpcError(w, r, http.StatusBadGateway, "unavailable", "could not read the file")
			return
		}
		s.streamMachineBody(w, r, exec, machine, p, ct, tag, totalSize, start, end, partial, cres.Stdout)
		return
	}

	initStart := int64(0)
	initWant := machineReadChunk
	if spec.mode == machineRangeSpan {
		initStart = spec.start
		if spec.hasEnd {
			initWant = min(spec.end-spec.start+1, machineReadChunk)
		}
	}
	res, err := exec(machine, MachineStatRangeScript(p, initStart, initWant), 60)
	if err != nil {
		rpcError(w, r, http.StatusBadGateway, "unavailable", err.Error())
		return
	}
	if res.Code == 3 {
		rpcError(w, r, http.StatusNotFound, "not_found", "no such file")
		return
	}
	if res.Code == 5 {
		if totalSize, _, _, ok := parseMachineStatOut(res.Stdout); ok {
			if totalSize > machineReadLimit {
				rpcError(w, r, http.StatusRequestEntityTooLarge, "too_large", "the file is too large")
				return
			}
			writeRangeNotSatisfiable(w, totalSize)
			return
		}
		rpcError(w, r, http.StatusBadGateway, "unavailable", "could not read the file")
		return
	}
	if res.Code != 0 {
		rpcError(w, r, http.StatusBadGateway, "unavailable", "could not read the file")
		return
	}
	totalSize, tag, firstChunk, ok := parseMachineStatOut(res.Stdout)
	if !ok {
		rpcError(w, r, http.StatusBadGateway, "unavailable", "could not read the file")
		return
	}
	if totalSize > machineReadLimit {
		rpcError(w, r, http.StatusRequestEntityTooLarge, "too_large", "the file is too large")
		return
	}
	start, end, partial, ok := resolveMachineByteRange(spec, totalSize)
	if !ok {
		writeRangeNotSatisfiable(w, totalSize)
		return
	}
	s.streamMachineBody(w, r, exec, machine, p, ct, tag, totalSize, start, end, partial, firstChunk)
}

func setMachineTag(h http.Header, tag string) {
	if tag != "" {
		h.Set("ETag", tag)
	}
}

func (s *Service) streamMachineBody(
	w http.ResponseWriter, r *http.Request, exec MachineExec,
	machine, p, ct, tag string, totalSize, start, end int64, partial bool, firstChunk []byte,
) {
	length := int64(0)
	if end >= start {
		length = end - start + 1
	}
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", ct)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", "private, no-cache")
	setMachineTag(h, tag)
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	if partial {
		h.Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(totalSize, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	if length <= 0 {
		return
	}
	fl, _ := w.(http.Flusher)
	if int64(len(firstChunk)) > length {
		firstChunk = firstChunk[:length]
	}
	pos := start
	if len(firstChunk) > 0 {
		if _, err := w.Write(firstChunk); err != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
		pos += int64(len(firstChunk))
	}
	for pos <= end {
		if r.Context().Err() != nil {
			return
		}
		want := min(machineReadChunk, end-pos+1)
		res, err := exec(machine, MachineRangeScript(p, pos, want), 60)
		if err != nil || res.Code != 0 || len(res.Stdout) == 0 {
			return
		}
		chunk := res.Stdout
		if int64(len(chunk)) > want {
			chunk = chunk[:want]
		}
		if _, err := w.Write(chunk); err != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
		pos += int64(len(chunk))
	}
}

type coreCallFn func(method string, params any, timeout time.Duration) (any, error)

func runMachineExecInput(coreCall coreCallFn, machine, line string, input []byte, timeoutS int) (MachineResult, error) {
	params := obj("on", machine, "line", line, "timeout", float64(timeoutS))
	if len(input) > 0 {
		params.Set("input", base64.StdEncoding.EncodeToString(input))
	}
	r, err := coreCall("machine.exec", params, time.Duration(timeoutS+5)*time.Second)
	if err != nil {
		return MachineResult{}, err
	}
	o := objOf(r)
	res := MachineResult{Code: -1}
	if c, ok := numAt(o, "code"); ok {
		res.Code = int(c)
	}
	out, _ := strAt(o, "stdout")
	res.Stdout, _ = base64.StdEncoding.DecodeString(out)
	return res, nil
}

// machineShellPath builds a shell expression resolving dest on a POSIX machine
// (absolute paths as quoted literals, relative paths under $HOME).
func machineShellPath(dest string) string {
	if path.IsAbs(dest) {
		return machineShq(dest)
	}
	clean := strings.TrimPrefix(path.Clean(dest), "./")
	if clean == "" || clean == "." {
		return `"$HOME"`
	}
	return `"$HOME"/` + machineShq(clean)
}

// writeRemoteMachineFile streams rd in 4 MiB chunks onto machine at dest (via
// machine.exec stdin), atomically moving the temporary file into place and
// returning the resolved absolute path on machine.
func writeRemoteMachineFile(coreCall coreCallFn, machine, dest, dirMode, fileMode string, rd io.Reader) (string, error) {
	var randBuf [6]byte
	_, _ = rand.Read(randBuf[:])
	tag := hex.EncodeToString(randBuf[:])
	dir := path.Dir(dest)
	base := path.Base(dest)
	tmpDest := path.Join(dir, ".alma-part-"+tag+"-"+base)
	dirExpr := machineShellPath(dir)
	tmpExpr := machineShellPath(tmpDest)
	destExpr := machineShellPath(dest)

	cleanup := func() {
		_, _ = runMachineExecInput(coreCall, machine, "rm -f -- "+tmpExpr+"\n", nil, 15)
	}

	buf := make([]byte, machineWriteChunk)
	first := true
	for {
		n, rerr := io.ReadFull(rd, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			if !first {
				cleanup()
			}
			return "", rerr
		}
		if n == 0 && !first {
			break
		}
		var line string
		if first {
			line = "d=" + dirExpr + "; t=" + tmpExpr + "; mkdir -p -- \"$d\""
			if dirMode != "" {
				line += " && chmod " + dirMode + " \"$d\""
			}
			line += " && cat > \"$t\"\n"
			first = false
		} else {
			line = "cat >> " + tmpExpr + "\n"
		}
		res, err := runMachineExecInput(coreCall, machine, line, buf[:n], 60)
		if err != nil {
			cleanup()
			return "", err
		}
		if res.Code != 0 {
			cleanup()
			return "", errors.New("could not write chunk to " + machine)
		}
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			break
		}
	}
	finLine := "t=" + tmpExpr + "; dst=" + destExpr + ";"
	if fileMode != "" {
		finLine += " chmod " + fileMode + " \"$t\" &&"
	}
	finLine += " mv -f -- \"$t\" \"$dst\" && printf '%s\\n' \"$dst\"\n"
	res, err := runMachineExecInput(coreCall, machine, finLine, nil, 30)
	if err != nil {
		cleanup()
		return "", err
	}
	if res.Code != 0 {
		cleanup()
		return "", errors.New("could not finalize file on " + machine)
	}
	resolved := strings.TrimSpace(string(res.Stdout))
	if resolved == "" {
		resolved = dest
	}
	return resolved, nil
}

// uploadRemoteMachineFile streams rd into machine's Alma herdr/uploads folder,
// returning the resolved absolute path on machine so agents there can read it
// directly and UploadImagesIn still recognizes it.
func uploadRemoteMachineFile(coreCall coreCallFn, machine, stamp, name, ext string, rd io.Reader) (string, error) {
	var randBuf [6]byte
	_, _ = rand.Read(randBuf[:])
	tag := hex.EncodeToString(randBuf[:])

	rootExpr := `if [ "$(uname -s)" = "Darwin" ]; then root="$HOME/Library/Application Support/alma/herdr/uploads"; else root="${XDG_DATA_HOME:-$HOME/.local/share}/alma/herdr/uploads"; fi`
	var pathSetup string
	if name != "" {
		pathSetup = rootExpr + `; d="$root/` + stamp + `"; dst="$d/"` + machineShq(name) + `; t="$d/.part-` + tag + `"`
	} else {
		pathSetup = rootExpr + `; d="$root"; dst="$d/` + stamp + ext + `"; t="$d/.part-` + tag + `"`
	}

	cleanup := func() {
		_, _ = runMachineExecInput(coreCall, machine, pathSetup+`; rm -f -- "$t"`+"\n", nil, 15)
	}

	buf := make([]byte, machineWriteChunk)
	first := true
	for {
		n, rerr := io.ReadFull(rd, buf)
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			if !first {
				cleanup()
			}
			return "", rerr
		}
		if n == 0 && !first {
			break
		}
		var line string
		if first {
			line = pathSetup + `; mkdir -p -- "$d" && chmod 700 "$d" && cat > "$t"` + "\n"
			first = false
		} else {
			line = pathSetup + `; cat >> "$t"` + "\n"
		}
		res, err := runMachineExecInput(coreCall, machine, line, buf[:n], 60)
		if err != nil {
			cleanup()
			return "", err
		}
		if res.Code != 0 {
			cleanup()
			return "", errors.New("could not upload to " + machine)
		}
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			break
		}
	}
	res, err := runMachineExecInput(coreCall, machine, pathSetup+`; chmod 600 "$t" && mv -f -- "$t" "$dst" && printf '%s\n' "$dst"`+"\n", nil, 30)
	if err != nil {
		cleanup()
		return "", err
	}
	if res.Code != 0 {
		cleanup()
		return "", errors.New("could not finalize upload on " + machine)
	}
	resolved := strings.TrimSpace(string(res.Stdout))
	if resolved == "" {
		return "", errors.New("empty remote upload path")
	}
	return resolved, nil
}
