package herdr

// H.264 encoding for the phone's live browser's video (app/z4_rtc.go), the
// sending side of what rtc_peer.go receives. Origin encodes the in-app
// browser's screencast with Chromium's WebRTC encoder
// (electron/iab-rtc-bridge.ts); the native app encodes its captures with
// the OS's encoder, cgo-free like the decoders: VideoToolbox through
// purego on macOS (z4_h264enc_darwin.go), Media Foundation's H.264
// encoder MFT through COM on Windows (z4_h264enc_windows.go), libavcodec
// (libx264, else libopenh264) through purego on Linux
// (z4_h264enc_linux.go). Where none loads the app answers rtc_start with
// rtc{state:'unavailable'}, as origin does without its bridge.

import (
	"image"
	"runtime"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/gctune"
)

// Z4H264 encodes pictures of one size.
type Z4H264 interface {
	// Encode encodes img (the size the encoder was made for); key asks
	// for an IDR. The access units go to the encoder's out func, from
	// Encode or from the encoder's own thread.
	Encode(img *image.RGBA, ts time.Duration, key bool) error
	// SetBitrate sets the target bitrate (bits per second).
	SetBitrate(bps int)
	Close()
}

// Z4H264Out takes an access unit (Annex B, SPS and PPS before each IDR);
// au is nil for a picture the encoder dropped (its rate control may skip
// one to keep the bitrate), which the caller may send again.
type Z4H264Out func(au []byte, key bool)

// z4EncoderName is the encoder the live stats name (encoderImplementation).
var z4EncoderName = map[string]string{"darwin": "VideoToolbox", "windows": "MediaFoundation", "linux": "libavcodec"}[runtime.GOOS]

// z4NewH264 makes an encoder, nil where the OS has none.
var z4NewH264 func(w, h int, profile string, bps int, out Z4H264Out) (Z4H264, error)

// z4H264Profiles lists the profiles the encoder makes, best first.
var z4H264Profiles func() []string

// Z4H264Profiles lists the H.264 profiles ("high", "main", "baseline")
// this machine encodes, best first; nil when it has no encoder.
func Z4H264Profiles() []string {
	if z4NewH264 == nil || z4H264Profiles == nil {
		return nil
	}
	return z4H264Profiles()
}

// Z4NewH264 makes a w×h encoder (even sizes) of profile at bps.
func Z4NewH264(w, h int, profile string, bps int, out Z4H264Out) (Z4H264, error) {
	return z4NewH264(w, h, profile, bps, out)
}

// z4ProfHEVC444 is the "profile" of an H.265 encoder fed 4:4:4 pictures
// (Mac to Mac: the viewer asks for it, the hardware makes it).
const z4ProfHEVC444 = "hevc444"

// z4HEVC444 tells whether this machine encodes HEVC 4:4:4 (nil: never).
var z4HEVC444 func() bool

// Z4HEVC444Available tells whether a viewer that asks for HEVC 4:4:4 can
// have it from this machine.
func Z4HEVC444Available() bool { return z4HEVC444 != nil && z4HEVC444() }

// z4HEVCType is an H.265 NAL unit's type.
func z4HEVCType(nal []byte) byte { return (nal[0] >> 1) & 0x3f }

// z4HEVCIsIRAP reports whether the Annex B access unit au starts a stream
// (an IDR, CRA or BLA picture).
func z4HEVCIsIRAP(au []byte) bool {
	irap := false
	rtcNALs(au, func(nal []byte) {
		if t := z4HEVCType(nal); t >= 16 && t <= 21 {
			irap = true
		}
	})
	return irap
}

// z4HEVCHasSPS reports whether au carries its parameter sets.
func z4HEVCHasSPS(au []byte) bool {
	sps := false
	rtcNALs(au, func(nal []byte) {
		if z4HEVCType(nal) == 33 {
			sps = true
		}
	})
	return sps
}

// z4ToYUV444 writes img's top-left w×h as 4:4:4 (Y plane, then a plane of
// Cb,Cr pairs), BT.601 video range like z4ToYUV.
func z4ToYUV444(img *image.RGBA, w, h int, y []byte, yStride int, uv []byte, uvStride int) {
	pix, stride := img.Pix, img.Stride
	for row := 0; row < h; row++ {
		p := pix[row*stride:]
		yo := y[row*yStride:]
		co := uv[row*uvStride:]
		for x := 0; x < w; x++ {
			q := p[4*x:]
			r, g, b := int32(q[0]), int32(q[1]), int32(q[2])
			yo[x] = z4Luma(q)
			co[2*x] = byte(((-38*r - 74*g + 112*b + 128) >> 8) + 128)
			co[2*x+1] = byte(((112*r - 94*g - 18*b + 128) >> 8) + 128)
		}
	}
}

// z4IsIDR reports whether the Annex B access unit au holds an IDR slice.
func z4IsIDR(au []byte) bool {
	idr := false
	rtcNALs(au, func(nal []byte) {
		if nal[0]&0x1f == 5 {
			idr = true
		}
	})
	return idr
}

// z4HasSPS reports whether au carries its parameter sets.
func z4HasSPS(au []byte) bool {
	sps := false
	rtcNALs(au, func(nal []byte) {
		if nal[0]&0x1f == 7 {
			sps = true
		}
	})
	return sps
}

// z4AnnexB appends the NAL units of an AVCC buffer (4-byte lengths) to dst
// with start codes.
func z4AnnexB(dst, avcc []byte) []byte {
	for len(avcc) >= 4 {
		n := int(avcc[0])<<24 | int(avcc[1])<<16 | int(avcc[2])<<8 | int(avcc[3])
		avcc = avcc[4:]
		if n <= 0 || n > len(avcc) {
			break
		}
		dst = append(dst, 0, 0, 0, 1)
		dst = append(dst, avcc[:n]...)
		avcc = avcc[n:]
	}
	return dst
}

// z4ToYUV writes img's top-left w×h (even) as 4:2:0, BT.601 video range,
// the decoders' default: chroma u and v at step uvStep (2 for NV12, with
// v = u[1:]). A big picture is split into bands of rows converted on
// several cores: on one core a 4K frame's conversion alone took a large
// share of each frame's time on Windows, where the encoder is in software
// (Discord: rgg).
func z4ToYUV(img *image.RGBA, w, h int, y []byte, yStride int, u, v []byte, uvStride, uvStep int) {
	Z4Bands(w, h, func(r0, r1 int) {
		z4ToYUVRows(img, w, r0, r1, y, yStride, u, v, uvStride, uvStep)
	})
}

// Z4Bands calls rows over [0,h) in bands of even rows, on several
// goroutines when a w×h picture is big enough to pay for them (which then
// has the process use every core, gctune.Wide), and returns when all are
// done.
func Z4Bands(w, h int, rows func(r0, r1 int)) {
	if w*h < 640*360 || h < 64 {
		rows(0, h)
		return
	}
	defer gctune.Wide()()
	n := min(runtime.GOMAXPROCS(0), 8)
	if n < 2 {
		rows(0, h)
		return
	}
	band := ((h+n-1)/n + 1) &^ 1
	var wg sync.WaitGroup
	for r0 := 0; r0 < h; r0 += band {
		r1 := min(r0+band, h)
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows(r0, r1)
		}()
	}
	wg.Wait()
}

// z4ToYUVRows is z4ToYUV for rows [r0,r1), r0 even.
func z4ToYUVRows(img *image.RGBA, w, r0, r1 int, y []byte, yStride int, u, v []byte, uvStride, uvStep int) {
	pix, stride := img.Pix, img.Stride
	for row := r0; row < r1; row += 2 {
		p0 := pix[row*stride:]
		p1 := pix[(row+1)*stride:]
		y0 := y[row*yStride:]
		y1 := y[(row+1)*yStride:]
		uo := u[(row/2)*uvStride:]
		vo := v[(row/2)*uvStride:]
		for x := 0; x < w; x += 2 {
			q00, q01, q10, q11 := p0[4*x:4*x+4], p0[4*x+4:4*x+8], p1[4*x:4*x+4], p1[4*x+4:4*x+8]
			sr := int32(q00[0]) + int32(q01[0]) + int32(q10[0]) + int32(q11[0])
			sg := int32(q00[1]) + int32(q01[1]) + int32(q10[1]) + int32(q11[1])
			sb := int32(q00[2]) + int32(q01[2]) + int32(q10[2]) + int32(q11[2])
			y0[x] = z4Luma(q00)
			y0[x+1] = z4Luma(q01)
			y1[x] = z4Luma(q10)
			y1[x+1] = z4Luma(q11)
			r, g, b := (sr+2)>>2, (sg+2)>>2, (sb+2)>>2
			c := (x / 2) * uvStep
			uo[c] = byte(((-38*r - 74*g + 112*b + 128) >> 8) + 128)
			vo[c] = byte(((112*r - 94*g - 18*b + 128) >> 8) + 128)
		}
	}
}

func z4Luma(p []byte) byte {
	return byte(((66*int32(p[0]) + 129*int32(p[1]) + 25*int32(p[2]) + 128) >> 8) + 16)
}
