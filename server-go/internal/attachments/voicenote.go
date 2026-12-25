package attachments

// Voice capsules (electron/personal/voiceNote.ts, voiceAudio.ts): the
// audio every client can play, its duration and waveform, written into
// gallery_cache as persistBinaryAttachment writes it.
//
//	POST /api/voice-notes  (raw bytes; X-Alma-Filename names the type)
//
// Every client plays AAC in .m4a, so anything else is converted when a
// converter is at hand: /usr/bin/afconvert on macOS, then ffmpeg from
// PATH. Without one, the bytes are kept as they are, unanalysed.

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// VoiceGroup is the voice-notes route's kill-switch name.
const VoiceGroup = "voice-notes"

// VoiceLimit is the route's express.raw limit (25mb).
const VoiceLimit = 25 * 1024 * 1024

const (
	waveformBars = 64
	maxVoiceMs   = 30 * 60 * 1000
	convTimeout  = 60 * time.Second
)

// ErrExotic: bytes whose analysis Node does in a way this port does not
// (a WAV with an odd sample width or non-finite samples); the caller
// defers to Node.
var ErrExotic = errors.New("voice: audio only Node analyses")

// RegisterVoice adds POST /api/voice-notes.
func (s *Service) RegisterVoice(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/voice-notes", VoiceGroup, true, s.uploadVoiceNote)
}

// VoiceNote is a capsule: what metadata.voice holds.
type VoiceNote struct {
	URL        string
	MediaType  string
	DurationMs float64
	Waveform   []float64
}

// Object is the note as Node's object literal {url, mediaType, durationMs, waveform}.
func (v *VoiceNote) Object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("url", v.URL)
	o.Set("mediaType", v.MediaType)
	o.Set("durationMs", v.DurationMs)
	wf := make([]any, len(v.Waveform))
	for i, x := range v.Waveform {
		wf[i] = x
	}
	o.Set("waveform", wf)
	return o
}

var audioTypes = map[string]bool{
	"audio/mp4": true, "audio/m4a": true, "audio/x-m4a": true, "audio/aac": true,
	"audio/wav": true, "audio/x-wav": true, "audio/wave": true, "audio/mpeg": true,
	"audio/mp3": true, "audio/ogg": true, "audio/webm": true,
}

var voiceFile = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9._-]{0,159}$`)

// Normalize is normalizeVoiceNote for a note this server stored: nil when
// Node's would be undefined.
func (v *VoiceNote) Normalize() *VoiceNote {
	name, ok := strings.CutPrefix(v.URL, marker)
	if !ok || len(v.URL) > 512 || strings.ContainsAny(name, "?#") || !voiceFile.MatchString(name) || strings.Contains(name, "..") {
		return nil
	}
	mt, _, _ := strings.Cut(strings.ToLower(v.MediaType), ";")
	mt = jsonx.TrimJS(mt)
	if !audioTypes[mt] {
		return nil
	}
	d := 0.0
	if !math.IsNaN(v.DurationMs) && !math.IsInf(v.DurationMs, 0) {
		d = jsRound(v.DurationMs)
	}
	out := &VoiceNote{URL: v.URL, MediaType: mt, DurationMs: math.Min(maxVoiceMs, math.Max(0, d))}
	nums := make([]float64, 0, len(v.Waveform))
	for i, x := range v.Waveform {
		if i == 4096 {
			break
		}
		if math.IsNaN(x) || math.IsInf(x, 0) {
			x = 0
		}
		nums = append(nums, math.Min(1, math.Max(0, x)))
	}
	if len(nums) > waveformBars {
		out.Waveform = downsampleWaveform(nums, waveformBars)
	} else {
		out.Waveform = make([]float64, len(nums))
		for i, x := range nums {
			out.Waveform[i] = jsRound(x*1000) / 1000
		}
	}
	return out
}

// jsRound is Math.round (floor(x+0.5) would round 0.49999999999999994 up).
func jsRound(x float64) float64 {
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	return r
}

// downsampleWaveform: values averaged into at most bars buckets, scaled so
// the loudest is 1.
func downsampleWaveform(values []float64, bars int) []float64 {
	n := len(values)
	if n == 0 || bars <= 0 {
		return []float64{}
	}
	count := min(bars, n)
	out := make([]float64, count)
	peak := math.Inf(-1)
	for i := range count {
		from := i * n / count
		to := max(from+1, (i+1)*n/count)
		sum := 0.0
		for j := from; j < to; j++ {
			sum += math.Abs(values[j])
		}
		out[i] = sum / float64(to-from)
		if math.IsNaN(out[i]) || math.IsNaN(peak) {
			peak = math.NaN()
		} else {
			peak = math.Max(peak, out[i])
		}
	}
	if !(peak > 0) {
		return make([]float64, count)
	}
	for i, v := range out {
		out[i] = jsRound(v/peak*1000) / 1000
	}
	return out
}

// wavInfo is voiceNote.ts wavInfo: ok=false when the bytes are not a PCM
// WAV; ErrExotic where Node's DataView reads would differ from these.
func wavInfo(b []byte) (durationMs float64, waveform []float64, ok bool, err error) {
	if len(b) < 44 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return 0, nil, false, nil
	}
	u16 := func(o int) int { return int(binary.LittleEndian.Uint16(b[o:])) }
	var format, channels, rate, bits int
	dataAt, dataLen := -1, 0
	for o := 12; o+8 <= len(b); {
		id := string(b[o : o+4])
		l := int(binary.LittleEndian.Uint32(b[o+4:]))
		body := o + 8
		if id == "fmt " && body+16 <= len(b) {
			format = u16(body)
			channels = u16(body + 2)
			rate = int(binary.LittleEndian.Uint32(b[body+4:]))
			bits = u16(body + 14)
			if format == 0xfffe && l >= 26 && body+26 <= len(b) {
				format = u16(body + 24)
			}
		} else if id == "data" {
			dataAt = body
			if l == 0 || l == 0xffffffff {
				dataLen = len(b) - body
			} else {
				dataLen = min(l, len(b)-body)
			}
			break
		}
		o = body + l + l%2
	}
	if dataAt < 0 || channels == 0 || rate == 0 || bits == 0 {
		return 0, nil, false, nil
	}
	if !(format == 1 || (format == 3 && bits == 32)) {
		return 0, nil, false, nil
	}
	if bits != 8 && bits != 16 && bits != 24 && bits != 32 {
		return 0, nil, false, ErrExotic
	}
	frameBytes := bits / 8 * channels
	frames := dataLen / frameBytes
	durationMs = jsRound(float64(frames) / float64(rate) * 1000)
	win := max(1, int(jsRound(float64(rate)/50)))
	sample := func(at int) float64 {
		switch {
		case format == 3:
			return float64(math.Float32frombits(binary.LittleEndian.Uint32(b[at:])))
		case bits == 8:
			return (float64(b[at]) - 128) / 128
		case bits == 16:
			return float64(int16(binary.LittleEndian.Uint16(b[at:]))) / 32768
		case bits == 24:
			v := int32(uint32(b[at]) | uint32(b[at+1])<<8 | uint32(b[at+2])<<16)
			return float64((v<<8)>>8) / 8388608
		}
		return float64(int32(binary.LittleEndian.Uint32(b[at:]))) / 2147483648
	}
	levels := []float64{}
	for f := 0; f < frames; f += win {
		end := min(frames, f+win)
		sum := 0.0
		for i := f; i < end; i++ {
			s := sample(dataAt + i*frameBytes)
			sum += s * s
		}
		lv := math.Sqrt(sum / float64(end-f))
		if math.IsNaN(lv) || math.IsInf(lv, 0) {
			return 0, nil, false, ErrExotic
		}
		levels = append(levels, lv)
	}
	return durationMs, downsampleWaveform(levels, waveformBars), true, nil
}

// voiceMediaType is the media type a voice file's extension stands for.
func voiceMediaType(fileName string) string {
	parts := strings.Split(strings.ToLower(fileName), ".")
	switch parts[len(parts)-1] {
	case "m4a", "mp4", "aac":
		return "audio/mp4"
	case "wav":
		return "audio/wav"
	case "mp3":
		return "audio/mpeg"
	case "ogg", "oga", "opus":
		return "audio/ogg"
	case "webm":
		return "audio/webm"
	}
	return "application/octet-stream"
}

type converter func(ctx context.Context, input, output, kind string) error

func runConv(ctx context.Context, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, convTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	hideWindow(cmd)
	return cmd.Run()
}

func afconvert(ctx context.Context, input, output, kind string) error {
	args := []string{"-f", "m4af", "-d", "aac", "-b", "48000", "-c", "1"}
	if kind == "wav" {
		args = []string{"-f", "WAVE", "-d", "LEI16@16000", "-c", "1"}
	}
	return runConv(ctx, "/usr/bin/afconvert", append(args, input, output)...)
}

func ffmpeg(ctx context.Context, input, output, kind string) error {
	args := []string{"-ac", "1", "-c:a", "aac", "-b:a", "48k", "-movflags", "+faststart"}
	if kind == "wav" {
		args = []string{"-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le"}
	}
	return runConv(ctx, "ffmpeg", append(append([]string{"-y", "-loglevel", "error", "-i", input}, args...), output)...)
}

func converters() []converter {
	var list []converter
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/afconvert"); err == nil {
			list = append(list, afconvert)
		}
	}
	return append(list, ffmpeg)
}

// convert: the first converter that turns input into a non-empty kind file.
func convert(ctx context.Context, input, dir, kind string) []byte {
	for i, c := range converters() {
		output := filepath.Join(dir, "out-"+kind+"-"+string(rune('0'+i))+"."+kind)
		if c(ctx, input, output, kind) != nil {
			continue
		}
		if b, err := os.ReadFile(output); err == nil && len(b) > 0 {
			return b
		}
	}
	return nil
}

type preparedVoice struct {
	bytes      []byte
	ext        string
	mediaType  string
	durationMs float64
	waveform   []float64
}

// prepareVoiceAudio: bytes (named fileName, for its type) as a playable
// voice note. Bad audio degrades; only a temp-dir failure is an error.
func prepareVoiceAudio(ctx context.Context, b []byte, fileName string) (*preparedVoice, error) {
	mediaType := voiceMediaType(fileName)
	ext := strings.ToLower(jsExtname(fileName))
	if ext == "" {
		ext = ".bin"
	}
	isWav := mediaType == "audio/wav"
	dir, err := os.MkdirTemp("", "alma-voice-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "in"+ext)
	if err := os.WriteFile(input, b, 0o644); err != nil {
		return nil, err
	}
	p := &preparedVoice{waveform: []float64{}}
	ok := false
	if isWav {
		p.durationMs, p.waveform, ok, err = wavInfo(b)
		if err != nil {
			return nil, err
		}
	}
	if !ok {
		if d, wf, ok2, err := wavInfo(convert(ctx, input, dir, "wav")); err != nil {
			return nil, err
		} else if ok2 {
			p.durationMs, p.waveform = d, wf
		} else {
			p.durationMs, p.waveform = 0, []float64{}
		}
	}
	switch mediaType {
	case "audio/mp4":
		p.bytes, p.ext, p.mediaType = b, ".m4a", mediaType
		return p, nil
	case "audio/mpeg":
		p.bytes, p.ext, p.mediaType = b, ".mp3", mediaType
		return p, nil
	}
	if m4a := convert(ctx, input, dir, "m4a"); m4a != nil {
		p.bytes, p.ext, p.mediaType = m4a, ".m4a", "audio/mp4"
		return p, nil
	}
	p.bytes, p.ext, p.mediaType = b, ext, mediaType
	if isWav {
		p.mediaType = "audio/wav"
	}
	return p, nil
}

// StoreVoiceNote is server.ts storeVoiceNote: the prepared audio written
// into gallery_cache (content-addressed), as a capsule.
func (s *Service) StoreVoiceNote(ctx context.Context, b []byte, fileName string) (*VoiceNote, error) {
	p, err := prepareVoiceAudio(ctx, b, fileName)
	if err != nil {
		return nil, err
	}
	name, ok := attachmentName(hash16(p.bytes), "voice"+p.ext)
	if !ok {
		return nil, ErrExotic
	}
	if _, err := writeOnce(s.cacheDir(), name, p.bytes); err != nil {
		return nil, err
	}
	return &VoiceNote{URL: marker + name, MediaType: p.mediaType, DurationMs: p.durationMs, Waveform: p.waveform}, nil
}

var hasAudioExt = lazyre.New(`(?i)\.[a-z0-9]{2,5}$`)

func (s *Service) uploadVoiceNote(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.DataDir == "" || over || len(body) > VoiceLimit || r.Header.Get("Content-Encoding") != "" {
		return httpx.ErrDefer
	}
	ct := r.Header.Get("Content-Type")
	var buf []byte
	if ct == "" {
		buf = body // express.raw's type() is always true: no type is still read
	} else {
		var ok bool
		if buf, ok = rawBody(r, body, over, func(string) bool { return true }); !ok {
			return httpx.ErrDefer
		}
	}
	if len(buf) == 0 {
		httpx.Error(w, r, http.StatusBadRequest, "No audio in request body")
		return nil
	}
	hs := r.Header.Values("X-Alma-Filename")
	if len(hs) > 1 {
		return httpx.ErrDefer // Node joins repeated custom headers with ", "
	}
	name := ""
	if len(hs) == 1 {
		name = hs[0]
		if d, ok := decodeURIComponent(name); ok {
			name = d
		}
	}
	if !hasAudioExt.MatchString(name) {
		t := strings.ToLower(ct)
		ext := "m4a"
		switch {
		case strings.Contains(t, "wav"):
			ext = "wav"
		case strings.Contains(t, "mpeg"):
			ext = "mp3"
		case strings.Contains(t, "ogg"):
			ext = "ogg"
		case strings.Contains(t, "webm"):
			ext = "webm"
		}
		name = "voice." + ext
	}
	base, ok := jsBasename(name)
	if !ok {
		return httpx.ErrDefer
	}
	voice, err := s.StoreVoiceNote(r.Context(), buf, base)
	if err != nil {
		return httpx.ErrDefer
	}
	o := voice.Object()
	o.Set("size", len(buf))
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

var voiceLocalURL = lazyre.New(`(?i)^https?://(?:localhost|127\.0\.0\.1)(?::\d+)?(/.*)$`)

// NormalizeVoiceRaw is normalizeVoiceNote on a client's metadata.voice
// (withNormalizedVoice's input): the note as Node's object literal, or nil
// where Node's is undefined (the key is dropped). A why where this port
// cannot vouch for Node's answer: non-ASCII in the url or media type
// (the regexes' and toLowerCase's case folding).
func NormalizeVoiceRaw(raw any) (*jsonx.Object, string) {
	r, _ := jsonx.AsObject(raw)
	if r == nil {
		return nil, "" // null, a primitive or an array: no url
	}
	url, _ := r.Val("url").(string)
	if url == "" || len(url) > 512 {
		return nil, ""
	}
	for i := 0; i < len(url); i++ {
		if url[i] >= 0x80 {
			return nil, "voice url not ASCII"
		}
	}
	p := url
	if m := voiceLocalURL.FindStringSubmatch(url); m != nil {
		p = m[1]
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	name, ok := strings.CutPrefix(p, marker)
	if !ok || !voiceFile.MatchString(name) || strings.Contains(name, "..") {
		return nil, ""
	}
	mt := ""
	if s, ok := r.Val("mediaType").(string); ok {
		for i := 0; i < len(s); i++ {
			if s[i] >= 0x80 {
				return nil, "voice media type not ASCII"
			}
		}
		mt, _, _ = strings.Cut(strings.ToLower(s), ";")
		mt = jsonx.TrimJS(mt)
	}
	if !audioTypes[mt] {
		return nil, ""
	}
	d := 0.0
	if x, ok := r.Val("durationMs").(float64); ok && !math.IsNaN(x) && !math.IsInf(x, 0) {
		d = jsRound(x)
	}
	var wf []float64
	if arr, ok := r.Val("waveform").([]any); ok {
		for i, v := range arr {
			if i == 4096 {
				break
			}
			x, ok := v.(float64)
			if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
				x = 0
			}
			wf = append(wf, math.Min(1, math.Max(0, x)))
		}
	}
	out := &VoiceNote{URL: marker + name, MediaType: mt, DurationMs: math.Min(maxVoiceMs, math.Max(0, d))}
	if len(wf) > waveformBars {
		out.Waveform = downsampleWaveform(wf, waveformBars)
	} else {
		out.Waveform = make([]float64, len(wf))
		for i, x := range wf {
			out.Waveform[i] = jsRound(x*1000) / 1000
		}
	}
	return out.Object(), ""
}
