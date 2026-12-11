package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestP4TRMAndScheduling(t *testing.T) {
	s, err := newService()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ref.Instructions) != 355 || len(s.tools) != 21 {
		t.Fatal("unexpected tool or instruction coverage")
	}
	row := s.lookup("vld.128.ip")
	c := compare(row, []string{"q0", "a0", "-16"}, 0x7f11039f)
	if c["matches"] != true {
		t.Fatalf("signed load immediate: %v", c)
	}
	got := s.analyze(object{"instructions": []any{"esp.vld.128.ip q0,x10,16", "esp.vadd.s16 q2,q0,q1"}})
	if got["complete"] != true || got["data_stall_cycles"] != 1 {
		t.Fatalf("load/use scheduling: %v", got)
	}
}

func TestInstructionOnlyAssembly(t *testing.T) {
	for _, source := range []string{".include \"text.s\"", "label: .incbin \"data\"", ".rept 100", "nop; nop"} {
		if _, err := cleanASM(source); err == nil {
			t.Errorf("unexpectedly accepted %q", source)
		}
	}
	if _, err := cleanASM("start: esp.vadd.s16 q0, q1, q2\r\n  nop # comment"); err != nil {
		t.Fatal(err)
	}
}

func TestCompressedManualSearch(t *testing.T) {
	name := filepath.Join(t.TempDir(), "corpus.json.gz")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	pages := make([]string, manualPageCount)
	pages[0], pages[2269], pages[2270] = "PPA SRM", "PPA SRM PPA SRM", "PPA SRM PPA SRM"
	if err := json.NewEncoder(z).Encode(object{"source_sha256": trmHash, "pages": pages}); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ESP32P4_TRM_CORPUS", name)
	matches := corpusTool(context.Background(), "search_manual", object{"query": "PPA SRM", "limit": float64(1)})
	if matches["total"] != 3 || len(matches["matches"].([]object)) != 1 {
		t.Fatalf("unexpected search result: %v", matches)
	}
	top := matches["matches"].([]object)[0]
	if top["citation"].(object)["page"] != 2270 {
		t.Fatalf("ranking or page ordering changed: %v", top)
	}
	page := corpusTool(context.Background(), "get_page", object{"page": float64(2270)})
	if page["text"] != pages[2269] {
		t.Fatalf("unexpected page result: %v", page)
	}
}
