//go:build !darwin

package app

import (
	"errors"
	"os"

	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
)

// Off macOS the onboarding and Christmas media fall back to mygo's own
// decoders (WAV, MP3, Ogg Vorbis): the FLAC, M4A and MP4 do not play, and
// the overlay shows its black backdrop and gradient alone.

// cvMediaPlays is whether the film and the music can be played here; what
// can't be played isn't downloaded either (41 MB, postmortem 741).
const cvMediaPlays = false

func cvOpenAudio(path string) (audio.Decoder, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	d, _, err := audio.NewDecoder(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return d, nil
}

func cvOpenVideo(path string, rate float64) (ui.VideoDecoder, error) {
	return nil, errors.New("video: no decoder on this platform")
}
