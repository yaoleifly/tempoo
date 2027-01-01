package herdr

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runSh(t *testing.T, line string) (int, []byte) {
	t.Helper()
	out, err := exec.Command("/bin/sh", "-c", line).Output()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), out
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, out
}

func runShInput(t *testing.T, line string, input []byte) (int, []byte) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", line)
	if len(input) > 0 {
		cmd.Stdin = bytes.NewReader(input)
	}
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), out
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, out
}

// A machine's folder is listed folders first, hidden entries too, odd
// names intact; a file is printed whole, a missing or too large one told.
func TestMachineFilesScripts(t *testing.T) {
	d := t.TempDir()
	for _, f := range []string{"b.txt", "A.md", ".env", "it's a file"} {
		if err := os.WriteFile(filepath.Join(d, f), []byte("hello "+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(d, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out := runSh(t, MachineListScript(d))
	if code != 0 {
		t.Fatalf("list exit %d", code)
	}
	got := ParseMachineList(out)
	want := []MachineEntry{{"src", true}, {".env", false}, {"A.md", false}, {"b.txt", false}, {"it's a file", false}}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if code, out := runSh(t, MachineListScript(t.TempDir())); code != 0 || len(ParseMachineList(out)) != 0 {
		t.Fatalf("empty folder: %d %q", code, out)
	}
	if code, _ := runSh(t, MachineListScript(filepath.Join(d, "nope"))); code != 3 {
		t.Fatalf("missing folder exit %d", code)
	}
	if code, out := runSh(t, MachineReadScript(filepath.Join(d, "it's a file"), 100)); code != 0 || string(out) != "hello it's a file" {
		t.Fatalf("read: %d %q", code, out)
	}
	if code, _ := runSh(t, MachineReadScript(filepath.Join(d, "b.txt"), 3)); code != 4 {
		t.Fatalf("too large exit %d", code)
	}
	if code, _ := runSh(t, MachineReadScript(filepath.Join(d, "src"), 100)); code != 3 {
		t.Fatalf("folder read exit %d", code)
	}
}

// Videos and large files (> 8 MiB) on an hc machine stream in 4 MiB chunks with
// HEAD, HTTP Range (206 Partial Content / 416), Accept-Ranges, and video/mp4 MIME type.
func TestServeMachineFileRangeAndLargeStream(t *testing.T) {
	d := t.TempDir()
	// 9 MiB + 123 bytes: exceeds the old 8 MiB ceiling and spans 3 chunks (4+4+1 MiB).
	payload := make([]byte, 9*1024*1024+123)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xff)
	}
	clip := filepath.Join(d, "promo.mp4")
	if err := os.WriteFile(clip, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var execCalls int
	shExec := func(_ string, line string, _ int) (MachineResult, error) {
		execCalls++
		code, out := runSh(t, line)
		return MachineResult{Code: code, Stdout: out}, nil
	}
	svc := &Service{}

	// 1. HEAD returns video/mp4, Accept-Ranges, and exact Content-Length in 1 call.
	execCalls = 0
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodHead, "/api/herdr/machine/read?machine=hq&path="+clip, nil)
	svc.serveMachineFile(rec, req, shExec, "hq", clip)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD status=%d bodyLen=%d", rec.Code, rec.Body.Len())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("HEAD Content-Type=%q, want video/mp4", ct)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Fatalf("HEAD Accept-Ranges=%q, want bytes", ar)
	}
	if cl := rec.Header().Get("Content-Length"); cl != strconv.Itoa(len(payload)) {
		t.Fatalf("HEAD Content-Length=%q, want %d", cl, len(payload))
	}
	if execCalls != 1 {
		t.Fatalf("HEAD execCalls=%d, want 1", execCalls)
	}

	// 2. WKWebView initial probe: Range: bytes=0-1 in 1 exec call.
	execCalls = 0
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/herdr/machine/read?machine=hq&path="+clip, nil)
	req.Header.Set("Range", "bytes=0-1")
	svc.serveMachineFile(rec, req, shExec, "hq", clip)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("Range 0-1 status=%d, want 206", rec.Code)
	}
	if cr := rec.Header().Get("Content-Range"); cr != "bytes 0-1/"+strconv.Itoa(len(payload)) {
		t.Fatalf("Content-Range=%q", cr)
	}
	if !bytes.Equal(rec.Body.Bytes(), payload[:2]) {
		t.Fatalf("Range 0-1 bytes mismatch")
	}
	if execCalls != 1 {
		t.Fatalf("Range 0-1 execCalls=%d, want 1", execCalls)
	}

	// 3. Open-ended mid-file range spanning multiple 4 MiB chunks.
	execCalls = 0
	const midStart = 4*1024*1024 + 500
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/herdr/machine/read?machine=hq&path="+clip, nil)
	req.Header.Set("Range", "bytes="+strconv.Itoa(midStart)+"-")
	svc.serveMachineFile(rec, req, shExec, "hq", clip)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("mid range status=%d, want 206", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), payload[midStart:]) {
		t.Fatalf("mid range mismatch: got %d bytes, want %d", rec.Body.Len(), len(payload)-midStart)
	}
	if execCalls != 2 {
		t.Fatalf("mid range execCalls=%d, want 2", execCalls)
	}

	// 4. Suffix range: last 64 bytes.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/herdr/machine/read?machine=hq&path="+clip, nil)
	req.Header.Set("Range", "bytes=-64")
	svc.serveMachineFile(rec, req, shExec, "hq", clip)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), payload[len(payload)-64:]) {
		t.Fatalf("suffix range status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// 5. Out-of-bounds range -> 416 with exact total size.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/herdr/machine/read?machine=hq&path="+clip, nil)
	req.Header.Set("Range", "bytes=99999999-")
	svc.serveMachineFile(rec, req, shExec, "hq", clip)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("OOB status=%d, want 416", rec.Code)
	}
	if cr := rec.Header().Get("Content-Range"); cr != "bytes */"+strconv.Itoa(len(payload)) {
		t.Fatalf("416 Content-Range=%q", cr)
	}

	// 6. Full GET without Range streams all 9+ MiB across 3 chunks without hitting 413.
	execCalls = 0
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/herdr/machine/read?machine=hq&path="+clip, nil)
	svc.serveMachineFile(rec, req, shExec, "hq", clip)
	if rec.Code != http.StatusOK {
		t.Fatalf("full GET status=%d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), payload) {
		t.Fatalf("full GET mismatch: got %d, want %d", rec.Body.Len(), len(payload))
	}
	if execCalls != 3 {
		t.Fatalf("full GET execCalls=%d, want 3", execCalls)
	}
}

// A phone that has the file already asks whether it changed: the same file is
// answered 304 from the stat alone, a rewritten one is sent whole, and a
// broken-off download goes on only in the same file (X: @heyiwei5).
func TestServeMachineFileUnchangedIsNotSentAgain(t *testing.T) {
	p := filepath.Join(t.TempDir(), "it's a report.pdf")
	first, second := []byte("first version of it"), []byte("other version of it")
	write := func(b []byte, at time.Time) {
		t.Helper()
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Unix(1_700_000_000, 0)
	write(first, at)
	var lines []string
	shExec := func(_ string, line string, _ int) (MachineResult, error) {
		lines = append(lines, line)
		code, out := runSh(t, line)
		return MachineResult{Code: code, Stdout: out}, nil
	}
	ask := func(method string, headers ...string) *httptest.ResponseRecorder {
		lines = nil
		req := httptest.NewRequest(method, "/api/herdr/pane/sent", nil)
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		(&Service{}).serveMachineFile(rec, req, shExec, "box", p)
		return rec
	}
	want := func(what string, rec *httptest.ResponseRecorder, code int, body []byte) {
		t.Helper()
		if rec.Code != code || !bytes.Equal(rec.Body.Bytes(), body) {
			t.Fatalf("%s: %d %q, want %d %q", what, rec.Code, rec.Body.Bytes(), code, body)
		}
	}

	rec := ask(http.MethodGet)
	want("first time", rec, 200, first)
	tag := rec.Header().Get("ETag")
	if len(tag) < 10 || tag[0] != '"' { // the phones take no weak one
		t.Fatalf("ETag %q", tag)
	}
	if h := ask(http.MethodHead).Header().Get("ETag"); h != tag {
		t.Fatalf("HEAD says %q, GET %q", h, tag)
	}
	rec = ask(http.MethodGet, "If-None-Match", tag)
	want("again", rec, 304, nil)
	if rec.Header().Get("ETag") != tag || len(lines) != 1 || strings.Contains(lines[0], "head -c") {
		t.Fatalf("304 with %v after %q", rec.Header(), lines)
	}
	want("the rest", ask(http.MethodGet, "Range", "bytes=6-", "If-Range", tag), 206, first[6:])

	// As long as before, and written in the same second.
	write(second, at.Add(time.Millisecond))
	rec = ask(http.MethodGet, "If-None-Match", tag)
	want("rewritten", rec, 200, second)
	if now := rec.Header().Get("ETag"); now == tag || now == "" {
		t.Fatalf("ETag stays %q", now)
	}
	want("the rest of another file", ask(http.MethodGet, "Range", "bytes=6-", "If-Range", tag), 200, second)
	write(nil, at)
	want("emptied", ask(http.MethodGet, "If-None-Match", tag), 200, nil)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if rec = ask(http.MethodGet, "If-None-Match", tag); rec.Code != 404 {
		t.Fatalf("gone: %d", rec.Code)
	}

	// A machine whose stat is unknown says no tag, and sends the file as before.
	size, none, body, ok := parseMachineStatOut([]byte("3 \nabc"))
	if size != 3 || none != "" || string(body) != "abc" || !ok || machineTagIn("*", none) {
		t.Fatalf("no mark: %d %q %q %v", size, none, body, ok)
	}
}

// Remote machine chunked writes and uploads stream files over 8 MiB cleanly via
// machine.exec stdin without hitting herdr-core's 8 MiB per-message limit.
func TestWriteAndUploadRemoteMachineChunks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	payload := make([]byte, 5*1024*1024+17) // spans 2 x 4 MiB chunks
	for i := range payload {
		payload[i] = byte((i*17 + 3) & 0xff)
	}
	var calls int
	coreCall := func(method string, params any, _ time.Duration) (any, error) {
		if method != "machine.exec" {
			t.Fatalf("unexpected method %q", method)
		}
		calls++
		po := objOf(params)
		line, _ := strAt(po, "line")
		var in []byte
		if raw, ok := strAt(po, "input"); ok && raw != "" {
			var err error
			in, err = base64.StdEncoding.DecodeString(raw)
			if err != nil {
				t.Fatal(err)
			}
		}
		code, out := runShInput(t, line, in)
		return obj("code", float64(code), "stdout", base64.StdEncoding.EncodeToString(out)), nil
	}

	dst := filepath.Join(home, "out", "big.mp4")
	gotPath, err := writeRemoteMachineFile(coreCall, "hq", dst, "", "644", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("writeRemoteMachineFile: %v", err)
	}
	if gotPath != dst {
		t.Fatalf("gotPath=%q, want %q", gotPath, dst)
	}
	if calls != 3 { // 2 write chunks + 1 finalize
		t.Fatalf("write calls=%d, want 3", calls)
	}
	gotBytes, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("written bytes mismatch (err=%v len=%d)", err, len(gotBytes))
	}

	calls = 0
	upPath, err := uploadRemoteMachineFile(coreCall, "hq", "20261228-170000-deadbeef", "", ".png", bytes.NewReader(payload[:128]))
	if err != nil {
		t.Fatalf("uploadRemoteMachineFile: %v", err)
	}
	if !strings.Contains(upPath, "/herdr/uploads/20261228-170000-deadbeef.png") {
		t.Fatalf("upload path=%q", upPath)
	}
	upBytes, err := os.ReadFile(upPath)
	if err != nil || !bytes.Equal(upBytes, payload[:128]) {
		t.Fatalf("uploaded bytes mismatch (err=%v len=%d)", err, len(upBytes))
	}
}
