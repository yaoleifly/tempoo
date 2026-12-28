package audio

import (
	"errors"
	"math"
	"sync/atomic"
	"syscall/js"
	"testing"
	"time"
)

func TestInputRejection(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"NotAllowedError", ErrMicrophoneDenied},
		{"SecurityError", ErrMicrophoneDenied},
		{"NotFoundError", ErrNoInput},
	} {
		cause := js.Global().Get("Error").New("capture failed")
		cause.Set("name", tc.name)
		_, err := awaitInput(js.Global().Get("Promise").Call("reject", cause))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}

// Run the js/wasm test binary in a secure browser after a user gesture.
// A generated tone gives us a real MediaStream without microphone access.
func TestBrowserInput(t *testing.T) {
	class := js.Global().Get("AudioContext")
	if !class.Truthy() {
		t.Skip("requires browser Web Audio")
	}
	ctx := class.New(map[string]any{"sampleRate": 48000})
	defer ctx.Call("close")
	if _, err := awaitInput(ctx.Call("resume")); err != nil {
		t.Fatal(err)
	}
	osc := ctx.Call("createOscillator")
	osc.Get("frequency").Set("value", 500)
	dest := ctx.Call("createMediaStreamDestination")
	osc.Call("connect", dest)
	osc.Call("start")
	defer osc.Call("stop")
	stream := dest.Get("stream")
	track := stream.Call("getAudioTracks").Index(0)
	var calls atomic.Int32
	period := make(chan float64, 1)
	stop, _, err := openInputStream(stream, 16000, func(s []float32) {
		calls.Add(1)
		// Count full swings. The resampler's ringing at the transition
		// from silence to the tone also crosses zero.
		first, last, count := -1, 0, 0
		negative := false
		for i, v := range s {
			if v < -0.4 {
				negative = true
			}
			if negative && v > 0.4 {
				negative = false
				if first == -1 {
					first = i
				}
				last = i
				count++
			}
		}
		if count >= 4 {
			select {
			case period <- float64(last-first) / float64(count-1):
			default:
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	in := &Input{stop: stop}
	defer in.Close()
	select {
	case got := <-period:
		if math.Abs(got-32) > 1 {
			t.Errorf("500 Hz at 16 kHz: got %.2f samples per cycle, want 32", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no tone from the worklet")
	}
	in.Close()
	if state := track.Get("readyState").String(); state != "ended" {
		t.Errorf("track after Close: %s", state)
	}
	n := calls.Load()
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != n {
		t.Error("received frames after Close")
	}
}

func TestBrowserInputSetupFailureStopsTrack(t *testing.T) {
	class := js.Global().Get("AudioContext")
	if !class.Truthy() {
		t.Skip("requires browser Web Audio")
	}
	ctx := class.New()
	defer ctx.Call("close")
	stream := ctx.Call("createMediaStreamDestination").Get("stream")
	// A sample rate of 1 Hz makes the AudioContext constructor throw.
	stop, _, err := openInputStream(stream, 1, func([]float32) {})
	if stop != nil {
		stop()
	}
	if err == nil || stream.Call("getAudioTracks").Index(0).Get("readyState").String() != "ended" {
		t.Fatal("invalid rate must fail and release the track")
	}
}
