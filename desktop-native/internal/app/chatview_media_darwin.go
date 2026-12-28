//go:build darwin

package app

import (
	"errors"
	"fmt"
	"image"
	"io"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/audio"
	"github.com/egoist/mygo/ui"
)

// The onboarding's <video> (an MP4) and <audio> (a FLAC), and the
// Christmas music (an M4A), decoded by the system, as Chromium's media
// stack does: AudioToolbox's ExtAudioFile for the sound, AVFoundation's
// AVAssetReader for the pictures. mygo's own decoders read WAV, MP3, Ogg
// Vorbis and GIF only.

var (
	cvMediaOnce sync.Once
	cvMediaErr  error

	cvCFURLCreateFromFileSystemRepresentation func(alloc uintptr, buf *byte, n int, dir bool) uintptr
	cvCFRelease                               func(uintptr)
	cvExtAudioFileOpenURL                     func(url uintptr, out *uintptr) int32
	cvExtAudioFileGetProperty                 func(ref uintptr, id uint32, size *uint32, data unsafe.Pointer) int32
	cvExtAudioFileSetProperty                 func(ref uintptr, id uint32, size uint32, data unsafe.Pointer) int32
	cvExtAudioFileRead                        func(ref uintptr, frames *uint32, abl unsafe.Pointer) int32
	cvExtAudioFileSeek                        func(ref uintptr, frame int64) int32
	cvExtAudioFileDispose                     func(ref uintptr) int32
	cvCMSampleBufferGetImageBuffer            func(sb uintptr) uintptr
	cvCVPixelBufferLockBaseAddress            func(pb uintptr, flags uint64) int32
	cvCVPixelBufferUnlockBaseAddress          func(pb uintptr, flags uint64) int32
	cvCVPixelBufferGetBaseAddress             func(pb uintptr) unsafe.Pointer
	cvCVPixelBufferGetBytesPerRow             func(pb uintptr) uintptr
	cvCVPixelBufferGetWidth                   func(pb uintptr) uintptr
	cvCVPixelBufferGetHeight                  func(pb uintptr) uintptr
)

func cvMediaLoad() error {
	cvMediaOnce.Do(func() {
		open := func(path string) uintptr {
			if cvMediaErr != nil {
				return 0
			}
			lib, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_GLOBAL)
			if err != nil {
				cvMediaErr = err
			}
			return lib
		}
		cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
		at := open("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox")
		cm := open("/System/Library/Frameworks/CoreMedia.framework/CoreMedia")
		cv := open("/System/Library/Frameworks/CoreVideo.framework/CoreVideo")
		open("/System/Library/Frameworks/Foundation.framework/Foundation")
		open("/System/Library/Frameworks/AVFoundation.framework/AVFoundation")
		if cvMediaErr != nil {
			return
		}
		purego.RegisterLibFunc(&cvCFURLCreateFromFileSystemRepresentation, cf, "CFURLCreateFromFileSystemRepresentation")
		purego.RegisterLibFunc(&cvCFRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&cvExtAudioFileOpenURL, at, "ExtAudioFileOpenURL")
		purego.RegisterLibFunc(&cvExtAudioFileGetProperty, at, "ExtAudioFileGetProperty")
		purego.RegisterLibFunc(&cvExtAudioFileSetProperty, at, "ExtAudioFileSetProperty")
		purego.RegisterLibFunc(&cvExtAudioFileRead, at, "ExtAudioFileRead")
		purego.RegisterLibFunc(&cvExtAudioFileSeek, at, "ExtAudioFileSeek")
		purego.RegisterLibFunc(&cvExtAudioFileDispose, at, "ExtAudioFileDispose")
		purego.RegisterLibFunc(&cvCMSampleBufferGetImageBuffer, cm, "CMSampleBufferGetImageBuffer")
		purego.RegisterLibFunc(&cvCVPixelBufferLockBaseAddress, cv, "CVPixelBufferLockBaseAddress")
		purego.RegisterLibFunc(&cvCVPixelBufferUnlockBaseAddress, cv, "CVPixelBufferUnlockBaseAddress")
		purego.RegisterLibFunc(&cvCVPixelBufferGetBaseAddress, cv, "CVPixelBufferGetBaseAddress")
		purego.RegisterLibFunc(&cvCVPixelBufferGetBytesPerRow, cv, "CVPixelBufferGetBytesPerRow")
		purego.RegisterLibFunc(&cvCVPixelBufferGetWidth, cv, "CVPixelBufferGetWidth")
		purego.RegisterLibFunc(&cvCVPixelBufferGetHeight, cv, "CVPixelBufferGetHeight")
	})
	return cvMediaErr
}

// ---- sound: ExtAudioFile ----

// cvASBD is AudioStreamBasicDescription.
type cvASBD struct {
	SampleRate       float64
	FormatID         uint32
	FormatFlags      uint32
	BytesPerPacket   uint32
	FramesPerPacket  uint32
	BytesPerFrame    uint32
	ChannelsPerFrame uint32
	BitsPerChannel   uint32
	Reserved         uint32
}

// cvABL is an AudioBufferList of one AudioBuffer.
type cvABL struct {
	n, _     uint32
	channels uint32
	size     uint32
	data     unsafe.Pointer
}

const (
	cvPropFileFormat   = 0x66666d74 // 'ffmt'
	cvPropClientFormat = 0x63666d74 // 'cfmt'
	cvPropFileFrames   = 0x2366726d // '#frm'
	cvFormatLPCM       = 0x6c70636d // 'lpcm'
)

// cvExtAudio is an audio.Decoder over ExtAudioFile, reading interleaved
// float32 at the file's own rate.
type cvExtAudio struct {
	ref      uintptr
	rate     int
	channels int
	frames   int64
	abl      cvABL
}

// cvMediaPlays is whether the film and the music can be played here.
const cvMediaPlays = true

func cvOpenAudio(path string) (audio.Decoder, error) {
	if err := cvMediaLoad(); err != nil {
		return nil, err
	}
	b := append([]byte(path), 0)
	url := cvCFURLCreateFromFileSystemRepresentation(0, &b[0], len(path), false)
	if url == 0 {
		return nil, errors.New("audio: bad path")
	}
	defer cvCFRelease(url)
	d := &cvExtAudio{}
	if st := cvExtAudioFileOpenURL(url, &d.ref); st != 0 {
		return nil, fmt.Errorf("audio: ExtAudioFileOpenURL %d", st)
	}
	var file cvASBD
	size := uint32(unsafe.Sizeof(file))
	if st := cvExtAudioFileGetProperty(d.ref, cvPropFileFormat, &size, unsafe.Pointer(&file)); st != 0 {
		d.close()
		return nil, fmt.Errorf("audio: file format %d", st)
	}
	d.rate, d.channels = int(file.SampleRate), min(2, max(1, int(file.ChannelsPerFrame)))
	client := cvASBD{
		SampleRate: file.SampleRate, FormatID: cvFormatLPCM, FormatFlags: 1 | 8, // float, packed
		BytesPerPacket: uint32(4 * d.channels), FramesPerPacket: 1, BytesPerFrame: uint32(4 * d.channels),
		ChannelsPerFrame: uint32(d.channels), BitsPerChannel: 32,
	}
	if st := cvExtAudioFileSetProperty(d.ref, cvPropClientFormat, uint32(unsafe.Sizeof(client)), unsafe.Pointer(&client)); st != 0 {
		d.close()
		return nil, fmt.Errorf("audio: client format %d", st)
	}
	size = 8
	if cvExtAudioFileGetProperty(d.ref, cvPropFileFrames, &size, unsafe.Pointer(&d.frames)) != 0 {
		d.frames = -1
	}
	runtime.SetFinalizer(d, (*cvExtAudio).close)
	return d, nil
}

func (d *cvExtAudio) SampleRate() int { return d.rate }
func (d *cvExtAudio) Channels() int   { return d.channels }
func (d *cvExtAudio) Len() int64      { return d.frames }

func (d *cvExtAudio) Read(buf []float32) (int, error) {
	frames := uint32(len(buf) / d.channels)
	if frames == 0 || d.ref == 0 {
		return 0, nil
	}
	d.abl = cvABL{n: 1, channels: uint32(d.channels), size: frames * uint32(4*d.channels), data: unsafe.Pointer(&buf[0])}
	st := cvExtAudioFileRead(d.ref, &frames, unsafe.Pointer(&d.abl))
	runtime.KeepAlive(buf)
	if st != 0 {
		return 0, fmt.Errorf("audio: read %d", st)
	}
	if frames == 0 {
		return 0, io.EOF
	}
	return int(frames) * d.channels, nil
}

func (d *cvExtAudio) SetPosition(frame int64) error {
	if st := cvExtAudioFileSeek(d.ref, frame); st != 0 {
		return fmt.Errorf("audio: seek %d", st)
	}
	return nil
}

func (d *cvExtAudio) close() {
	if d.ref != 0 {
		cvExtAudioFileDispose(d.ref)
		d.ref = 0
	}
}

// ---- pictures: AVAssetReader ----

var (
	cvSel = objc.RegisterName
)

func cvNSString(s string) objc.ID {
	b := append([]byte(s), 0)
	id := objc.ID(objc.GetClass("NSString")).Send(cvSel("stringWithUTF8String:"), &b[0])
	runtime.KeepAlive(b)
	return id
}

// cvPool pushes an autorelease pool on this OS thread and pins the calling
// goroutine to it: a pool belongs to the thread that made it, and the decoder
// runs on plain goroutines, which Go may move to another thread between new
// and drain (draining there pops a pool that thread never pushed: SIGSEGV in
// objc_autoreleasePoolPop). Release it with cvDrain.
func cvPool() objc.ID {
	runtime.LockOSThread()
	return objc.ID(objc.GetClass("NSAutoreleasePool")).Send(cvSel("new"))
}

func cvDrain(pool objc.ID) {
	pool.Send(cvSel("drain"))
	runtime.UnlockOSThread()
}

// cvAVVideo is a ui.VideoDecoder over AVAssetReader: BGRA frames, at most
// cvVideoMaxW wide (a larger video is sampled down), each shown for its
// frame time slowed by rate (the <video>'s playbackRate).
type cvAVVideo struct {
	path  string
	frame time.Duration
	// reader and output are retained.
	reader, output objc.ID
	img            *image.RGBA
}

const cvVideoMaxW = 1920

func cvOpenVideo(path string, rate float64) (ui.VideoDecoder, error) {
	if err := cvMediaLoad(); err != nil {
		return nil, err
	}
	d := &cvAVVideo{path: path}
	if err := d.Rewind(); err != nil {
		return nil, err
	}
	if d.frame <= 0 {
		d.frame = time.Second / 30
	}
	d.frame = time.Duration(float64(d.frame) / rate)
	runtime.SetFinalizer(d, (*cvAVVideo).close)
	return d, nil
}

func (d *cvAVVideo) close() {
	if d.reader != 0 {
		d.reader.Send(cvSel("cancelReading"))
		d.reader.Send(cvSel("release"))
		d.output.Send(cvSel("release"))
		d.reader, d.output = 0, 0
	}
}

func (d *cvAVVideo) Rewind() error {
	pool := cvPool()
	defer cvDrain(pool)
	d.close()
	url := objc.ID(objc.GetClass("NSURL")).Send(cvSel("fileURLWithPath:"), cvNSString(d.path))
	asset := objc.ID(objc.GetClass("AVURLAsset")).Send(cvSel("URLAssetWithURL:options:"), url, objc.ID(0))
	tracks := asset.Send(cvSel("tracksWithMediaType:"), cvNSString("vide"))
	if tracks == 0 || objc.Send[uint64](tracks, cvSel("count")) == 0 {
		return errors.New("video: no video track")
	}
	track := tracks.Send(cvSel("objectAtIndex:"), uint64(0))
	if d.frame == 0 {
		if fps := objc.Send[float32](track, cvSel("nominalFrameRate")); fps > 0 {
			d.frame = time.Duration(float64(time.Second) / float64(fps))
		}
	}
	reader := objc.ID(objc.GetClass("AVAssetReader")).Send(cvSel("assetReaderWithAsset:error:"), asset, uintptr(0))
	if reader == 0 {
		return errors.New("video: no reader")
	}
	format := objc.ID(objc.GetClass("NSNumber")).Send(cvSel("numberWithUnsignedInt:"), uint32(0x42475241)) // 'BGRA'
	settings := objc.ID(objc.GetClass("NSDictionary")).Send(cvSel("dictionaryWithObject:forKey:"), format, cvNSString("PixelFormatType"))
	output := objc.ID(objc.GetClass("AVAssetReaderTrackOutput")).Send(cvSel("assetReaderTrackOutputWithTrack:outputSettings:"), track, settings)
	if output == 0 {
		return errors.New("video: no output")
	}
	output.Send(cvSel("setAlwaysCopiesSampleData:"), false)
	reader.Send(cvSel("addOutput:"), output)
	if !objc.Send[bool](reader, cvSel("startReading")) {
		return errors.New("video: cannot read")
	}
	d.reader, d.output = reader.Send(cvSel("retain")), output.Send(cvSel("retain"))
	return nil
}

func (d *cvAVVideo) Next() (ui.VideoFrame, error) {
	if d.output == 0 {
		return ui.VideoFrame{}, io.EOF
	}
	pool := cvPool()
	defer cvDrain(pool)
	sb := uintptr(d.output.Send(cvSel("copyNextSampleBuffer")))
	if sb == 0 {
		return ui.VideoFrame{}, io.EOF
	}
	defer cvCFRelease(sb)
	pb := cvCMSampleBufferGetImageBuffer(sb)
	if pb == 0 {
		return ui.VideoFrame{}, errors.New("video: no image")
	}
	cvCVPixelBufferLockBaseAddress(pb, 1)
	defer cvCVPixelBufferUnlockBaseAddress(pb, 1)
	base := cvCVPixelBufferGetBaseAddress(pb)
	stride := int(cvCVPixelBufferGetBytesPerRow(pb))
	w, h := int(cvCVPixelBufferGetWidth(pb)), int(cvCVPixelBufferGetHeight(pb))
	if base == nil || w == 0 || h == 0 {
		return ui.VideoFrame{}, errors.New("video: empty image")
	}
	step := 1
	for w/step > cvVideoMaxW {
		step++
	}
	ow, oh := w/step, h/step
	if d.img == nil || d.img.Rect.Dx() != ow || d.img.Rect.Dy() != oh {
		d.img = image.NewRGBA(image.Rect(0, 0, ow, oh))
	}
	src := unsafe.Slice((*byte)(base), stride*h)
	dst := d.img.Pix
	for y := 0; y < oh; y++ {
		row := src[y*step*stride:]
		out := dst[y*d.img.Stride:]
		for x := 0; x < ow; x++ {
			s := row[x*step*4:]
			o := out[x*4:]
			o[0], o[1], o[2], o[3] = s[2], s[1], s[0], 255
		}
	}
	return ui.VideoFrame{Image: d.img, Duration: d.frame}, nil
}
