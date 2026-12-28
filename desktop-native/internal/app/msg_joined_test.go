package app

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func joinedParts(names ...string) []api.Part {
	parts := []api.Part{{Type: "text", Text: "look"}}
	for i, n := range names {
		parts = append(parts, api.Part{Type: "file", MediaType: "image/jpeg", Filename: n,
			URL: "http://localhost:23001/api/gallery/cache/attachment-" + itoa(i+1) + ".jpg"})
	}
	return parts
}

const joinedURL = "http://localhost:23001/api/gallery/cache/joined/attachment-1.jpg,attachment-2.jpg,attachment-3.jpg"

func TestMsgJoinAt(t *testing.T) {
	parts := joinedParts("shot (1 of 3).jpg", "shot (2 of 3).jpg", "shot (3 of 3).jpg", "cat.jpg")
	for k := 1; k <= 3; k++ {
		j, ok := msgJoinAt(parts, k)
		if !ok || j.first != 1 || j.n != 3 || j.url != joinedURL || j.name != "shot.jpg" {
			t.Fatalf("part %d: %+v %v", k, j, ok)
		}
	}
	for _, k := range []int{0, 4, 5, -1} {
		if j, ok := msgJoinAt(parts, k); ok {
			t.Fatalf("part %d is of %+v", k, j)
		}
	}
	// A part is gone, another picture is in between, or they are not files
	// of the server's: each shows itself.
	for _, names := range [][]string{
		{"shot (1 of 3).jpg", "shot (2 of 3).jpg"},
		{"shot (1 of 2).jpg", "other (2 of 2).jpg"},
		{"shot (2 of 2).jpg", "shot (1 of 2).jpg"},
		{"shot (1 of 9).jpg"},
	} {
		if j, ok := msgJoinAt(joinedParts(names...), 1); ok {
			t.Fatalf("%q are %+v", names, j)
		}
	}
	data := joinedParts("shot (1 of 2).jpg", "shot (2 of 2).jpg")
	data[1].URL, data[2].URL = "data:image/jpeg;base64,AA", "data:image/jpeg;base64,BB"
	if _, ok := msgJoinAt(data, 1); ok {
		t.Fatal("pictures that were not uploaded were joined")
	}
}

// One picture went out in three parts: the bubble and the lightbox show it
// as one, and as its parts when the server can't put it together.
func TestMsgCutPictureShowsAsOne(t *testing.T) {
	for _, tc := range []struct {
		name string
		pic  func() *cvTeamPic
		want int
	}{
		{"joined", func() *cvTeamPic { return &cvTeamPic{src: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 40, 4000)))} }, 1},
		{"loading", func() *cvTeamPic { return &cvTeamPic{loading: true} }, 1},
		{"the server has no such picture", func() *cvTeamPic { return &cvTeamPic{failed: true} }, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := liveApp()
			m := &api.Message{ID: "m1"}
			m.Message.Role = "user"
			m.Message.Parts = joinedParts("shot (1 of 3).jpg", "shot (2 of 3).jpg", "shot (3 of 3).jpg", "cat.jpg")
			pics := map[string]*cvTeamPic{joinedURL: tc.pic()}
			for _, pt := range m.Message.Parts[1:] {
				pics[pt.URL] = &cvTeamPic{src: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 40, 60)))}
			}
			a.msgState().media.pics = pics
			drawn := 0
			for k := 1; k <= 3; k++ {
				if _, _, draw := a.msgShown(m.Message.Parts, k); draw {
					drawn++
				}
			}
			if drawn != tc.want {
				t.Fatalf("%d pictures drawn, want %d", drawn, tc.want)
			}
			if set := a.msgFileImgSet(nil, m, 4); len(set.imgs) != tc.want+1 || set.idx != tc.want {
				t.Fatalf("the lightbox has %d pictures at %d", len(set.imgs), set.idx)
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Children(func() {
					for k := 1; k <= 4; k++ {
						a.msgFilePart(c, a.palette(c), nil, m, k)
					}
				})
			}, 800, 1600)
			tt.Frame()
			got := len(tt.FindAll("Image"))
			if tc.name == "loading" {
				got += len(tt.FindAll("Loading image..."))
			}
			if got != tc.want+1 {
				t.Fatalf("the bubble shows %d pictures, want %d", got, tc.want+1)
			}
		})
	}
}
