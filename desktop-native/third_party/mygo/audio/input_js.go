package audio

import (
	"fmt"
	"syscall/js"
	"unsafe"
)

// Like Linux and Windows, ask for access when opening the device. A
// separate permission probe would open the browser microphone twice.
func microphoneAccess() string { return MicrophoneGranted }

func requestMicrophoneAccess(done func(bool)) { go done(true) }

// The worklet is a sink: never play the microphone back to the user.
// Batch render quanta before crossing into Go, about 11 ms at 48 kHz.
const inputFrames = 512

const inputWorklet = `
class MyGoInput extends AudioWorkletProcessor {
	constructor() {
		super();
		this.samples = new Float32Array(%d);
		this.bytes = new Uint8Array(this.samples.buffer);
		this.used = 0;
	}
	process(inputs) {
		const mono = inputs[0][0];
		if (!mono) return true;
		for (let i = 0; i < mono.length; i++) {
			this.samples[this.used++] = mono[i];
			if (this.used === this.samples.length) {
				this.port.postMessage(this.bytes);
				this.used = 0;
			}
		}
		return true;
	}
}
registerProcessor("mygo-input", MyGoInput);
`

// OpenInput runs on the recorder goroutine, off the JS event callback.
func awaitInput(promise js.Value) (js.Value, error) {
	type result struct {
		value js.Value
		err   error
	}
	done := make(chan result, 1)
	ok := js.FuncOf(func(_ js.Value, args []js.Value) any {
		done <- result{value: args[0]}
		return nil
	})
	defer ok.Release()
	fail := js.FuncOf(func(_ js.Value, args []js.Value) any {
		done <- result{err: inputError(args[0])}
		return nil
	})
	defer fail.Release()
	promise.Call("then", ok, fail)
	r := <-done
	return r.value, r.err
}

func inputError(reason js.Value) error {
	if reason.Type() == js.TypeObject {
		switch reason.Get("name").String() {
		case "NotAllowedError", "SecurityError":
			return ErrMicrophoneDenied
		case "NotFoundError":
			return ErrNoInput
		}
	}
	return fmt.Errorf("audio: opening microphone: %s", js.Global().Get("String").Invoke(reason).String())
}

func openInputDevice(rate int, voice bool, onFrames func([]float32)) (func(), Processing, error) {
	nav := js.Global().Get("navigator")
	if !nav.Truthy() || !js.Global().Get("AudioContext").Truthy() || !js.Global().Get("AudioWorkletNode").Truthy() {
		return nil, Processing{}, ErrInputUnsupported
	}
	devices := nav.Get("mediaDevices")
	if !devices.Truthy() || !devices.Get("getUserMedia").Truthy() {
		return nil, Processing{}, ErrInputUnsupported
	}
	constraints := map[string]any{
		"channelCount":     1,
		"echoCancellation": voice,
		"noiseSuppression": voice,
		"autoGainControl":  voice,
	}
	stream, err := awaitInput(devices.Call("getUserMedia", map[string]any{"audio": constraints}))
	if err != nil {
		return nil, Processing{}, err
	}
	return openInputStream(stream, rate, onFrames)
}

// The input owns its context. The playback context can be suspended or
// running at another rate. Web Audio converts the stream to the requested
// rate and mixes all input channels down to mono before the worklet.
func openInputStream(stream js.Value, rate int, onFrames func([]float32)) (stop func(), proc Processing, err error) {
	track := stream.Call("getAudioTracks").Index(0)
	var ctx js.Value
	closeStream := func() {
		track.Call("stop")
		if ctx.Truthy() {
			ctx.Call("close")
		}
	}
	defer func() {
		// In particular AudioContext can throw synchronously for a rate
		// the browser does not support. Always turn the microphone off.
		if stop == nil {
			closeStream()
		}
		if v := recover(); v != nil {
			if e, ok := v.(js.Error); ok {
				err = inputError(e.Value)
			} else {
				panic(v)
			}
		}
	}()
	ctx = js.Global().Get("AudioContext").New(map[string]any{"sampleRate": rate})
	worklet := ctx.Get("audioWorklet")
	if !worklet.Truthy() {
		return nil, Processing{}, ErrInputUnsupported
	}
	blob := js.Global().Get("Blob").New([]any{fmt.Sprintf(inputWorklet, inputFrames)}, map[string]any{"type": "text/javascript"})
	urls := js.Global().Get("URL")
	url := urls.Call("createObjectURL", blob)
	defer urls.Call("revokeObjectURL", url)
	if _, err := awaitInput(worklet.Call("addModule", url)); err != nil {
		return nil, Processing{}, err
	}
	if _, err := awaitInput(ctx.Call("resume")); err != nil {
		return nil, Processing{}, err
	}
	settings := track.Call("getSettings")
	proc = Processing{
		EchoCancellation: settings.Get("echoCancellation").Truthy(),
		NoiseSuppression: settings.Get("noiseSuppression").Truthy(),
		AutoGainControl:  settings.Get("autoGainControl").Truthy(),
	}
	source := ctx.Call("createMediaStreamSource", stream)
	node := js.Global().Get("AudioWorkletNode").New(ctx, "mygo-input", map[string]any{
		"channelCount": 1, "channelCountMode": "explicit", "numberOfOutputs": 0,
	})
	source.Call("connect", node)
	port := node.Get("port")
	var samples [inputFrames]float32
	buf := unsafe.Slice((*byte)(unsafe.Pointer(&samples[0])), len(samples)*4)
	frames := js.FuncOf(func(_ js.Value, args []js.Value) any {
		js.CopyBytesToGo(buf, args[0].Get("data"))
		onFrames(samples[:])
		return nil
	})
	port.Set("onmessage", frames)
	return func() {
		port.Set("onmessage", js.Null())
		port.Call("close")
		frames.Release()
		source.Call("disconnect")
		closeStream()
	}, proc, nil
}
