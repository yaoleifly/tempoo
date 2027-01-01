package app

import (
	_ "embed"
	"encoding/binary"
	"sync"

	"github.com/egoist/mygo/audio"
)

// The notification chime is Alma's own sound, the same file the phones
// ring with (design-assets/notification-chime/gen.mjs renders it: two short
// sine notes rising E5 → B5, under half a second). It is a 16-bit mono PCM
// WAV, decoded once and replayed.

//go:embed alma_chime.wav
var qwNtChimeWAV []byte

// qwNtChimeVolume keeps the card's chime as soft as it was: the file
// peaks at −1 dBFS, as a notification sound file does.
const qwNtChimeVolume = 0.35

var (
	qwNtChimeOnce  sync.Once
	qwNtChimeSound *audio.Sound
)

// qwNtChimePCM decodes the WAV's samples at volume, with its sample rate;
// nil when the file is not 16-bit mono PCM.
func qwNtChimePCM(wav []byte, volume float64) (pcm []float32, rate int) {
	if len(wav) < 12 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, 0
	}
	var data []byte
	mono16 := false
	for off := 12; off+8 <= len(wav); {
		id := string(wav[off : off+4])
		size := int(binary.LittleEndian.Uint32(wav[off+4 : off+8]))
		body := wav[off+8 : min(len(wav), off+8+size)]
		switch id {
		case "fmt ":
			if len(body) >= 16 {
				mono16 = binary.LittleEndian.Uint16(body[0:2]) == 1 && binary.LittleEndian.Uint16(body[2:4]) == 1 &&
					binary.LittleEndian.Uint16(body[14:16]) == 16
				rate = int(binary.LittleEndian.Uint32(body[4:8]))
			}
		case "data":
			data = body
		}
		off += 8 + size + size&1
	}
	if !mono16 || rate <= 0 || len(data) < 2 {
		return nil, 0
	}
	pcm = make([]float32, len(data)/2)
	for i := range pcm {
		pcm[i] = float32(float64(int16(binary.LittleEndian.Uint16(data[2*i:]))) / 32768 * volume)
	}
	return pcm, rate
}

// qwNtPlayChime plays the chime; overlapping calls ring together.
func qwNtPlayChime() {
	if qwNt.owner != nil && qwNt.owner.qq2006ThemeActive(gwmDark) {
		qwNt.owner.qq2006Sfx("msg", false)
		return
	}
	qwNtChimeOnce.Do(func() {
		if pcm, rate := qwNtChimePCM(qwNtChimeWAV, qwNtChimeVolume); pcm != nil {
			qwNtChimeSound = audio.NewSound(rate, 1, pcm)
		}
	})
	if qwNtChimeSound != nil {
		qwNtChimeSound.Play()
	}
}
