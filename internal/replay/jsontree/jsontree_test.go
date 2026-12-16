package jsontree

import "testing"

func TestParseKeepsOrderNumbersAndDuplicates(t *testing.T) {
	n, err := Parse([]byte(` {"b":1.0,"a":[1,1e0,null,true],"b":"x"} `))
	if err != nil {
		t.Fatal(err)
	}
	if got := n.String(); got != `{"b":1.0,"a":[1,1e0,null,true],"b":"x"}` {
		t.Errorf("String = %s", got)
	}
	if n.Get("b").Text != "1.0" || n.At("a.1").Text != "1e0" || n.At("a.2").Kind != Null {
		t.Errorf("values: %v %v %v", n.Get("b"), n.At("a.1"), n.At("a.2"))
	}
	if n.At("a.9") != nil || n.At("c") != nil || n.At("b.x") != nil {
		t.Error("missing paths must be nil")
	}
}

func TestParseRejectsTrailingContent(t *testing.T) {
	if _, err := Parse([]byte(`{} x`)); err == nil {
		t.Error("trailing content accepted")
	}
	if _, err := Parse([]byte(`{"a":`)); err == nil {
		t.Error("truncated JSON accepted")
	}
}

func TestWalkVisitsInDocumentOrder(t *testing.T) {
	n, _ := Parse([]byte(`{"x":{"y":["a","b"]},"z":"c"}`))
	var paths []string
	n.Walk(func(p string, _ *Node) { paths = append(paths, p) })
	want := []string{"", "x", "x.y", "x.y.0", "x.y.1", "z"}
	if len(paths) != len(want) {
		t.Fatalf("paths %v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("path %d = %q, want %q", i, paths[i], want[i])
		}
	}
}
