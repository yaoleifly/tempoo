package searchlist

import (
	"encoding/json"
	"os"
	"testing"
)

func TestParse(t *testing.T) {
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text, Words string
		Pages             [][3]string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		pages, words := Parse(c.Text)
		if len(pages) != len(c.Pages) {
			t.Errorf("%s: pages = %q", c.Name, pages)
			continue
		}
		for i, p := range pages {
			if got := [3]string{p.Title, p.URL, p.Text}; got != c.Pages[i] {
				t.Errorf("%s: page %d\n got %q\nwant %q", c.Name, i+1, got, c.Pages[i])
			}
		}
		if words != c.Words {
			t.Errorf("%s: words\n got %q\nwant %q", c.Name, words, c.Words)
		}
	}
}
