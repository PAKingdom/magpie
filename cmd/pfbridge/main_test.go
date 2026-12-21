package main

import "testing"

func TestPinnedModel(t *testing.T) {
	if !validArgs([]string{"privacy-filter-q8-80efc1803eda.gguf"}) {
		t.Fatal("expected pinned pf-v5 model")
	}
	for _, a := range [][]string{nil, {"other.gguf"}, {"--list-devices"}, {"privacy-filter-q8-80efc1803eda.gguf", "extra"}} {
		if validArgs(a) {
			t.Fatal(a)
		}
	}
}
