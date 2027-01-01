package app

import (
	"strings"
	"testing"
)

// Links written without spaces, as most models write them, reach the
// renderer apart from their nodes; everything else is left as it is.
func TestM2BmLinks(t *testing.T) {
	for _, c := range [][2]string{
		{"A-->B", "A --> B"},
		{"A[Start]-->B[Middle]", "A[Start] --> B[Middle]"},
		{"B-->C[End]", "B --> C[End]"},
		{"A-->|yes|B", "A -->|yes| B"},
		{"A --> |yes| B", "A  -->|yes|  B"},
		{"A--yes-->B", "A -- yes --> B"},
		{"A-- yes, so -->B", "A -- yes, so --> B"},
		{"A==big==>B", "A == big ==> B"},
		{"A-.maybe.->B", "A -. maybe .-> B"},
		{"A---B", "A --- B"},
		{"A--->B", "A --> B"},
		{"A--xB", "A --> B"},
		{"A x--x B", "A  <-->  B"},
		{"A<-->B", "A <--> B"},
		{"A-.->B-->C & D", "A -.-> B --> C & D"},
		{"my-node-->other-node{x-->y}", "my-node --> other-node{x-->y}"},
		{`A["a [b-->c"]-->B(("d--e"))`, `A["a [b-->c"] --> B(("d--e"))`},
		{"A-->B;B-->C", "A --> B\nB --> C"},
		{"A-->F>flag]", "A --> F>flag]"},
		{"A[still being wri-->", "A[still being wri-->"},
		{"  %% a-->b", "  %% a-->b"},
		{"  linkStyle 0 stroke:#f--f", "  linkStyle 0 stroke:#f--f"},
		{"  A[one]", "  A[one]"},
	} {
		if got := strings.TrimPrefix(m2BmLinks("graph TD\n"+c[0]), "graph TD\n"); got != c[1] {
			t.Errorf("%q\n got %q\nwant %q", c[0], got, c[1])
		}
	}
	for _, same := range []string{
		"stateDiagram-v2\n[*]-->Idle",
		"sequenceDiagram\nAlice-->>Bob: hi",
		"classDiagram\nAnimal<|--Dog",
		"erDiagram\nA||--o{B : has",
		"", "graph TD", "---\ntitle: x",
	} {
		if got := m2BmLinks(same); got != same {
			t.Errorf("%q became %q", same, got)
		}
	}
	if got := m2BmLinks("\n%% note\nflowchart LR;A-->B"); got != "\n%% note\nflowchart LR\nA --> B" {
		t.Errorf("one line: %q", got)
	}
}

// The renderer draws the same picture for both ways of writing.
func TestM2BmUnspacedLinksDraw(t *testing.T) {
	eng, err := m2BmLoad()
	if err != nil {
		t.Fatal(err)
	}
	draw := func(code string) string {
		svg, err, _ := eng.render(m2BmLinks(code), false)
		if err != nil {
			t.Fatal(err)
		}
		return svg
	}
	for _, c := range [][2]string{
		{"graph TD\nA[Start]-->B[Middle]\nB-->C[End]\n", "graph TD\nA[Start] --> B[Middle]\nB --> C[End]\n"},
		{"graph TD\nA-->|yes|B{Ok?}\nA--no-->C\nB-.->C\n", "graph TD\nA -->|yes| B{Ok?}\nA -->|no| C\nB -.-> C\n"},
		{"flowchart LR;a-b-->c;c---d;", "flowchart LR\na-b --> c\nc --- d\n"},
	} {
		got, want := draw(c[0]), draw(c[1])
		if want == "" || got != want {
			t.Errorf("%q isn't drawn as %q (%d and %d bytes)", c[0], c[1], len(got), len(want))
		}
	}
}
