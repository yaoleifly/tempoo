package cloudstt

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"testing"
)

// formOf reads a multipart body into its fields; a file field's value is
// "filename|content-type|bytes".
func formOf(t *testing.T, c call) map[string]string {
	t.Helper()
	_, params, err := mime.ParseMediaType(c.Headers["content-type"])
	if err != nil {
		t.Fatalf("content-type %q: %v", c.Headers["content-type"], err)
	}
	r := multipart.NewReader(bytes.NewReader(c.Body), params["boundary"])
	out := map[string]string{}
	var order []string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p)
		v := string(b)
		if p.FileName() != "" {
			v = p.FileName() + "|" + p.Header.Get("Content-Type") + "|" + v
		}
		out[p.FormName()] = v
		order = append(order, p.FormName())
	}
	out["#order"] = ""
	for _, n := range order {
		out["#order"] += n + ","
	}
	return out
}

// openai-compatible.test.ts (X: @Oxidane1).
func TestOpenAICompatible(t *testing.T) {
	// Keyless: no Authorization; the file, model and language as multipart.
	fx := newFixture(t, `{"whisper":{"provider":"openai-compatible","language":"zh"},"speechProviders":{"openai-compatible":{"baseUrl":" http://localhost:8000/v1/ ","sttModel":"large-v3"}}}`,
		ok(`{"text":" 你好，世界 "}`))
	fx.want(t, "/api/speech/transcribe", []byte("RIFF-voice"), 200, `{"text":"你好，世界","language":"zh"}`, "Content-Type", "audio/wav")
	c := fx.f.calls[0]
	if c.Method != "POST" || c.URL != "http://localhost:8000/v1/audio/transcriptions" {
		t.Fatalf("%s %s", c.Method, c.URL)
	}
	if _, has := c.Headers["authorization"]; has {
		t.Fatalf("authorization %q", c.Headers["authorization"])
	}
	f := formOf(t, c)
	if f["file"] != "speech.wav|audio/wav|RIFF-voice" || f["model"] != "large-v3" || f["language"] != "zh" || f["#order"] != "file,model,language," {
		t.Fatalf("form %q", f)
	}

	// A key is a bearer token; whisper-1 by default; no language asked when detecting.
	fx = newFixture(t, `{"whisper":{"provider":"openai-compatible"},"speechProviders":{"openai-compatible":{"baseUrl":"https://api.example.com/v1","apiKey":"sk-x"}}}`,
		ok(`{"text":"hello","language":"en"}`), ok(" plain words \n"), ok(`{"text":"bonjour","language":"french"}`))
	fx.want(t, "/api/speech/transcribe", ogg, 200, `{"text":"hello","language":"en"}`, "Content-Type", "audio/ogg")
	c = fx.f.calls[0]
	if c.Headers["authorization"] != "Bearer sk-x" {
		t.Fatal(c.Headers)
	}
	if f := formOf(t, c); f["model"] != "whisper-1" || f["#order"] != "file,model," {
		t.Fatalf("form %q", f)
	}
	// response_format=text, and a verbose_json language named in full.
	fx.want(t, "/api/speech/transcribe", ogg, 200, `{"text":"plain words","language":null}`, "Content-Type", "audio/ogg")
	fx.want(t, "/api/speech/transcribe?language=fr", ogg, 200, `{"text":"bonjour","language":"fr"}`, "Content-Type", "audio/ogg")

	// Errors: the server's own message.
	fx = newFixture(t, `{"whisper":{"provider":"openai-compatible"},"speechProviders":{"openai-compatible":{"baseUrl":"http://h/v1"}}}`,
		reply{status: 401, body: `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`},
		reply{status: 500, body: "Internal Server Error"},
		reply{status: 404, body: `{"detail":"Model large-v9 not found"}`})
	fx.want(t, "/api/speech/transcribe", ogg, 502, `{"error":"OpenAI Compatible: HTTP 401 Incorrect API key provided"}`)
	fx.want(t, "/api/speech/transcribe", ogg, 502, `{"error":"OpenAI Compatible: HTTP 500 Internal Server Error"}`)
	fx.want(t, "/api/speech/transcribe", ogg, 502, `{"error":"OpenAI Compatible: HTTP 404 Model large-v9 not found"}`)

	// A base URL that is not http(s) is refused before anything is sent.
	fx = newFixture(t, `{"whisper":{"provider":"openai-compatible"},"speechProviders":{"openai-compatible":{"baseUrl":"localhost:8000/v1"}}}`)
	fx.want(t, "/api/speech/transcribe", ogg, 502, `{"error":"OpenAI Compatible: the Base URL must start with http:// or https://"}`)

	// Picked only with a base URL; a key alone is not enough.
	fx = newFixture(t, `{"whisper":{"provider":"openai-compatible"},"speechProviders":{"openai-compatible":{"apiKey":"k"}}}`)
	fx.want(t, "/api/speech/transcribe", ogg, 400, `{"error":"No speech provider is set up"}`, "Content-Type", "audio/ogg")

	// Test Recognition with the fields as typed.
	wav := pcm16ToWav(make([]byte, 64), 16000)
	fx = newFixture(t, `{"whisper":{"provider":"local"}}`, ok(`{"text":" 测试 "}`))
	post := func(body, want string) {
		t.Helper()
		fx.want(t, "/api/speech/test", []byte(body), 200, want, "Content-Type", "application/json")
	}
	post(`{"provider":"openai-compatible","config":{"baseUrl":"http://h/v1"},"audio":"`+base64.StdEncoding.EncodeToString(wav)+`","language":"zh"}`, `{"ok":true,"text":"测试"}`)
	if f := formOf(t, fx.f.calls[0]); f["file"] != "test.wav|audio/wav|"+string(wav) || f["language"] != "zh" {
		t.Fatalf("form %q", f)
	}
	post(`{"provider":"openai-compatible","config":{"apiKey":"k"}}`, `{"ok":false,"error":"No Base URL"}`)

	for in, want := range map[string]string{
		" http://10.0.0.2:9000/v1/audio/transcriptions/ ": "http://10.0.0.2:9000/v1/audio/transcriptions",
		"https://x.dev":     "https://x.dev/audio/transcriptions",
		"HTTP://X.dev/v1//": "HTTP://X.dev/v1/audio/transcriptions",
		"localhost:8000/v1": "",
		"":                  "",
	} {
		if got := openaiCompatibleEndpoint(in); got != want {
			t.Errorf("endpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

// openai-compatible.test.ts "reads aloud" (Discord: fan).
func TestOpenAICompatibleSpeak(t *testing.T) {
	settings := func(fields string) string {
		return `{"tts":{"provider":"openai-compatible"},"speechProviders":{"openai-compatible":{` + fields + `}}}`
	}
	w := wavOf(24000, 1, 1, 2)
	for _, c := range []struct{ name, fields, url, auth, body string }{
		{"its own service, no key", `"ttsBaseUrl":" http://localhost:8880/v1/ ","ttsModel":"kokoro","ttsVoice":"zf_xiaoxiao"`,
			"http://localhost:8880/v1/audio/speech", "", `{"model":"kokoro","input":"你好","voice":"zf_xiaoxiao","response_format":"wav"}`},
		{"the defaults", `"ttsBaseUrl":"https://tts.example.invalid/v1/audio/speech","ttsApiKey":" tk "`,
			"https://tts.example.invalid/v1/audio/speech", "Bearer tk", `{"model":"tts-1","input":"你好","voice":"alloy","response_format":"wav"}`},
		{"the speech-input service and its key", `"baseUrl":"https://api.example.invalid/v1/audio/transcriptions","apiKey":"sk"`,
			"https://api.example.invalid/v1/audio/speech", "Bearer sk", `{"model":"tts-1","input":"你好","voice":"alloy","response_format":"wav"}`},
		{"the speech-input service, a key of its own", `"baseUrl":"https://api.example.invalid/v1","apiKey":"sk","ttsApiKey":"tk"`,
			"https://api.example.invalid/v1/audio/speech", "Bearer tk", ""},
		{"the speech-input key stays with its service", `"baseUrl":"https://api.example.invalid/v1","apiKey":"sk","ttsBaseUrl":"http://localhost:8880/v1"`,
			"http://localhost:8880/v1/audio/speech", "", ""},
	} {
		fx := newFixture(t, settings(c.fields), ok(string(w)))
		wav, inGo, err := speak(t, speaker(t, fx), "你好")
		if !inGo {
			t.Fatalf("%s: deferred", c.name)
		}
		wantWav(t, wav, err, w)
		got := fx.f.calls[0]
		if got.Method != "POST" || got.URL != c.url || got.Headers["authorization"] != c.auth || c.body != "" && string(got.Body) != c.body {
			t.Errorf("%s: %s %s auth %q %s", c.name, got.Method, got.URL, got.Headers["authorization"], got.Body)
		}
	}

	for _, c := range []struct {
		name, fields string
		reply        reply
		want         string
	}{
		{"its error", `"ttsBaseUrl":"http://localhost:8880/v1"`, reply{status: 400, body: `{"error":{"message":"Voice alloy not found"}}`}, "OpenAI Compatible: HTTP 400 Voice alloy not found"},
		{"MP3", `"ttsBaseUrl":"http://localhost:8880/v1"`, ok("ID3\x04rest"), "OpenAI Compatible: asked for WAV audio, the service answered with MP3"},
		{"a bare MP3 frame", `"ttsBaseUrl":"http://localhost:8880/v1"`, ok("\xff\xfb\x90rest"), "OpenAI Compatible: asked for WAV audio, the service answered with MP3"},
		{"a page", `"ttsBaseUrl":"http://localhost:8880/v1"`, ok("<html>"), "OpenAI Compatible: asked for WAV audio, the service answered with something else"},
		{"no URL", `"ttsBaseUrl":"localhost:8880"`, reply{}, "OpenAI Compatible: the Base URL must start with http:// or https://"},
	} {
		fx := newFixture(t, settings(c.fields), c.reply)
		if _, inGo, err := speak(t, speaker(t, fx), "Hi"); !inGo || err == nil || err.Error() != c.want {
			t.Errorf("%s: %v %v, want %q", c.name, inGo, err, c.want)
		}
	}

	// A streaming server's header: its sizes are 0xffffffff.
	open := append([]byte(nil), w...)
	copy(open[4:8], "\xff\xff\xff\xff")
	copy(open[40:44], "\xff\xff\xff\xff")
	fx := newFixture(t, settings(`"ttsBaseUrl":"http://localhost:8880/v1"`), ok(string(open)))
	wav, _, err := speak(t, speaker(t, fx), "Hi")
	wantWav(t, wav, err, w)

	// No Base URL anywhere: the on-device voice.
	fx = newFixture(t, settings(`"ttsApiKey":"tk","ttsVoice":"alloy"`))
	if ready, ok := speaker(t, fx).Ready(t.Context()); ready || !ok {
		t.Fatal(ready, ok)
	}
}
