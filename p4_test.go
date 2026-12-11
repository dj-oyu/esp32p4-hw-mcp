package main

import "testing"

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
