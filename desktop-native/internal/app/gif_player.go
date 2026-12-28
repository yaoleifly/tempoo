package app

import "github.com/egoist/mygo/ui"

// gifPlayPixels is the largest GIF that plays: one frame of it is 16 MB
// unpacked, and a player keeps a few. A larger one stays still.
const gifPlayPixels = 4 << 20

// gifPlayer returns a player of the picture in b, over and over, when it
// is a GIF that moves; nil for every other picture. It unpacks the first
// frame, so call it off the UI's goroutine.
func gifPlayer(b []byte) *ui.VideoPlayer {
	if ui.GIFFrames(b) < 2 {
		return nil
	}
	if w, h := int(b[6])|int(b[7])<<8, int(b[8])|int(b[9])<<8; w*h > gifPlayPixels {
		return nil
	}
	d, err := ui.NewGIFDecoder(b)
	if err != nil {
		return nil
	}
	p, err := ui.NewVideoPlayer(d)
	if err != nil {
		return nil
	}
	return p.SetLoop(true)
}

// movingImage draws src, or play in its place when it moves. A video out
// of view waits where it stood, and one shows its first frame while the
// system asks for less motion.
func movingImage(c *ui.Context, src ui.ImageSource, play *ui.VideoPlayer) ui.Element {
	if play != nil {
		return ui.Video(c, play)
	}
	return ui.Image(c, src)
}
