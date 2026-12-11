#include "riscv/csr_pie.h"

.section .iram1,"ax",@progbits
.option push
.option arch,+xespv2p2
.option norvc

.global probe_verify
.type probe_verify,@function
probe_verify:
    csrsi CSR_PIE_STATE_REG, 1
    esp.vld.128.ip q1, a0, 16
    esp.vld.128.ip q2, a0, 0
    esp.vadd.s16 q0, q1, q2
    esp.vst.128.ip q0, a1, 0
    ret
.size probe_verify, .-probe_verify

/* q1/q2 supply inputs in both halves of a pair. q0 is the producer result. */
.macro measure name, producer, consumer, gap=0
    .balign 64
    .global \name
    .type \name,@function
\name:
    esp.vld.128.ip q1, a0, 16
    esp.vld.128.ip q2, a0, -16
    .rept 4
        nop
    .endr
    rdcycle t0
    .rept 64
        \producer
        .if \gap
            nop
        .endif
        \consumer
    .endr
    .rept 4
        nop
    .endr
    rdcycle t1
    sub a0, t1, t0
    ret
    .size \name, .-\name
.endm

measure load_dep, "esp.vld.128.ip q0, a0, 0", "esp.vadd.s16 q3, q0, q2"
measure load_ind, "esp.vld.128.ip q0, a0, 0", "esp.vadd.s16 q3, q1, q2"
measure load_gap_dep, "esp.vld.128.ip q0, a0, 0", "esp.vadd.s16 q3, q0, q2", 1
measure load_gap_ind, "esp.vld.128.ip q0, a0, 0", "esp.vadd.s16 q3, q1, q2", 1
measure add_dep, "esp.vadd.s16 q0, q1, q2", "esp.vadd.s16 q3, q0, q2"
measure add_ind, "esp.vadd.s16 q0, q1, q2", "esp.vadd.s16 q3, q1, q2"
measure mul_dep, "esp.vmul.s16 q0, q1, q2", "esp.vadd.s16 q3, q0, q2"
measure mul_ind, "esp.vmul.s16 q0, q1, q2", "esp.vadd.s16 q3, q1, q2"
measure mul_gap_dep, "esp.vmul.s16 q0, q1, q2", "esp.vadd.s16 q3, q0, q2", 1
measure mul_gap_ind, "esp.vmul.s16 q0, q1, q2", "esp.vadd.s16 q3, q1, q2", 1

.option pop
