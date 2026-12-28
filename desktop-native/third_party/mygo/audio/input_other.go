//go:build !darwin && !(linux && (amd64 || arm64)) && !(windows && (amd64 || arm64)) && !js

package audio

func openInputDevice(rate int, voice bool, onFrames func([]float32)) (func(), Processing, error) {
	return nil, Processing{}, ErrInputUnsupported
}

func microphoneAccess() string { return MicrophoneGranted }

func requestMicrophoneAccess(done func(bool)) { go done(true) }
