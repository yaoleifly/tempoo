package genreg

import "testing"

func TestEndGoDeletesMarkLocalInsteadOfWedgingOwnerNode(t *testing.T) {
	r := &Registry{}
	r.NodeSetGen("th-local", 1)
	if !r.GoOwnGen("th-local", "tu-local", 1) {
		t.Fatal("expected GoOwnGen to succeed")
	}
	if !r.MarkLocal("th-local", "tu-local") {
		t.Fatal("expected MarkLocal to succeed")
	}
	r.EndGo("th-local", "tu-local")
	if r.Busy("th-local") {
		t.Fatal("expected MarkLocal thread to be idle after EndGo, not wedged as OwnerNode")
	}
	if _, ok := r.Get("th-local"); ok {
		t.Fatal("expected MarkLocal entry to be deleted after EndGo")
	}

	// Non-local Go turns (where Node still holds the AbortController) still hand back to OwnerNode.
	r.NodeSetGen("th-node", 7)
	if !r.GoOwnGen("th-node", "tu-node", 7) {
		t.Fatal("expected GoOwnGen to succeed for non-local turn")
	}
	r.EndGo("th-node", "tu-node")
	e, ok := r.Get("th-node")
	if !ok || e.Owner != OwnerNode || e.Gid != 7 {
		t.Fatalf("expected non-local EndGo to hand back to OwnerNode(gid=7), got (%+v, %v)", e, ok)
	}
}
