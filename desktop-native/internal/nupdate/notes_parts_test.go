package nupdate

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Before/after numbers added above the notes by hand, once in English and
// once in Chinese, as v0.4.3104 carries them (Discord: humorce).
const partsBody = "## Performance: before → after\n\n**Long diffs scroll about four times faster.**\n\n" +
	"| | Before | After |\n| --- | --- | --- |\n| One step of a long diff | 24 ms | 6 ms |\n\n---\n\n" +
	"## 性能：优化前 → 优化后\n\n**长 diff 滚动快了大约四倍。**\n\n" +
	"| | 优化前 | 优化后 |\n| --- | --- | --- |\n| 长 diff 滚动一步 | 24 ms | 6 ms |\n\n---\n\n" +
	"## 0.4.3104\n\n### Improvements\n\n- Long diffs open sooner.\n\n" +
	"<details lang=\"zh-CN\">\n<summary>中文</summary>\n\n## 0.4.3104\n\n### 改进\n\n- 长 diff 打开更快。\n\n</details>\n\n" +
	"<details lang=\"ja\">\n<summary>日本語</summary>\n\n## 0.4.3104\n\n### 改善\n\n- 長い diff がすぐ開きます。\n\n</details>\n"

func TestNotesPartsStandInOneLanguage(t *testing.T) {
	rels := []release{{TagName: "v0.4.3104", Body: partsBody}}
	for _, tc := range []struct{ lang, want string }{
		{"en", "## 0.4.3104\n\n## Performance: before → after\n\n**Long diffs scroll about four times faster.**\n\n" +
			"| | Before | After |\n| --- | --- | --- |\n| One step of a long diff | 24 ms | 6 ms |\n\n---\n\n### Improvements\n\n- Long diffs open sooner."},
		{"zh", "## 0.4.3104\n\n## 性能：优化前 → 优化后\n\n**长 diff 滚动快了大约四倍。**\n\n" +
			"| | 优化前 | 优化后 |\n| --- | --- | --- |\n| 长 diff 滚动一步 | 24 ms | 6 ms |\n\n---\n\n### 改进\n\n- 长 diff 打开更快。"},
		// No Japanese numbers: the English ones, over the Japanese notes.
		{"ja", "## 0.4.3104\n\n## Performance: before → after\n\n**Long diffs scroll about four times faster.**\n\n" +
			"| | Before | After |\n| --- | --- | --- |\n| One step of a long diff | 24 ms | 6 ms |\n\n---\n\n### 改善\n\n- 長い diff がすぐ開きます。"},
	} {
		if got := mergeNotes(rels, "0.4.3103", "0.4.3104", tc.lang); got != tc.want {
			t.Errorf("%s =\n%s\nwant\n%s", tc.lang, got, tc.want)
		}
	}
}

func TestNotesPartsKeepWhatIsNotATranslation(t *testing.T) {
	for _, tc := range []struct{ name, body, lang, want string }{
		{"English parts all stay", "- a\n\n---\n\n- b", "zh", "- a\n\n---\n\n- b"},
		{"a heading's underline is no rule", "Fixes\n---\n\n- 修好了", "en", "Fixes\n---\n\n- 修好了"},
		{"English that quotes Chinese is English", "- a\n\n---\n\n- The button is called 「立即更新」 in Chinese now.", "zh",
			"- a\n\n---\n\n- The button is called 「立即更新」 in Chinese now."},
		{"Chinese alone is shown to everyone", "- 修好了更新窗口", "en", "- 修好了更新窗口"},
		{"a rule inside a translation belongs to it", "- a\n\n<details>\n<summary>中文</summary>\n\n- 甲\n\n---\n\n- 乙\n</details>", "zh", "- 甲\n\n---\n\n- 乙"},
		{"translations after a rule", "- a\n\n---\n\n<details>\n<summary>中文</summary>\n\n- 甲\n</details>", "zh", "- 甲"},
		{"and in English", "- a\n\n---\n\n<details>\n<summary>中文</summary>\n\n- 甲\n</details>", "en", "- a"},
	} {
		if got := localizeNotes(tc.body, tc.lang); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// GitHub's Atom feed has the rules as <hr>.
func TestAtomNotesKeepTheirRules(t *testing.T) {
	got := htmlNotesToMarkdown("<h2>Performance</h2>\n<p>Faster.</p>\n<hr>\n<h2>性能</h2>\n<p>更快了。</p>\n<hr />\n<h2>Fixes</h2>\n<ul>\n<li>a</li>\n</ul>")
	if want := "## Performance\n\nFaster.\n\n## Fixes\n\n- a"; strings.ReplaceAll(localizeNotes(got, "en"), "\n\n---", "") != want {
		t.Errorf("notes = %q", localizeNotes(got, "en"))
	}
}

// ALMA_NOTES_JSON names a downloaded release-notes.json: every release in it
// reads in one language.
func TestRealNotesReadInOneLanguage(t *testing.T) {
	path := os.Getenv("ALMA_NOTES_JSON")
	if path == "" {
		t.Skip("ALMA_NOTES_JSON not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rels []release
	if err := json.Unmarshal(raw, &rels); err != nil {
		t.Fatal(err)
	}
	for _, r := range rels {
		for _, lang := range []string{"en", "zh"} {
			got := localizeNotes(r.Body, lang)
			for _, p := range notesParts(got) {
				want := map[string]string{"zh": "zh"}[lang]
				if p.lang != want || len(p.in) > 0 {
					t.Errorf("%s in %s: a part in %q with %d translations: %.80q", r.TagName, lang, p.lang, len(p.in), p.text)
				}
			}
		}
	}
	t.Logf("%d releases", len(rels))
}
