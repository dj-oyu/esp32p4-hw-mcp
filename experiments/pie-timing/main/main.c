#include <inttypes.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include "esp_cpu.h"
#include "esp_chip_info.h"
#include "esp_private/esp_clk.h"
#include "esp_system.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

typedef uint32_t measure_fn(const int16_t *input);
extern measure_fn load_dep, load_ind, load_gap_dep, load_gap_ind;
extern measure_fn add_dep, add_ind, mul_dep, mul_ind, mul_gap_dep, mul_gap_ind;
extern void probe_verify(const int16_t *input, int16_t *output);

static _Alignas(16) int16_t input[16] = {1, 2, 3, 4, 5, 6, 7, 8, 8, 7, 6, 5, 4, 3, 2, 1};
static _Alignas(16) int16_t output[8];
enum { SAMPLES = 31 };

static const struct {
    const char *name;
    measure_fn *dependent;
    measure_fn *independent;
} probes[] = {
    {"load_add_d1", load_dep, load_ind},
    {"load_add_d2", load_gap_dep, load_gap_ind},
    {"add_add_d1", add_dep, add_ind},
    {"mul_add_d1", mul_dep, mul_ind},
    {"mul_add_d2", mul_gap_dep, mul_gap_ind},
};

static void print_samples(const uint32_t samples[SAMPLES])
{
    for (unsigned i = 0; i < SAMPLES; ++i) {
        printf("%s%" PRIu32, i ? "," : "", samples[i]);
    }
}

void app_main(void)
{
    esp_chip_info_t chip;
    esp_chip_info(&chip);
    for (;;) {
        probe_verify(input, output);
        bool correct = true;
        for (unsigned lane = 0; lane < 8; ++lane) {
            correct = correct && output[lane] == input[lane] + input[lane + 8];
        }
        printf("P4PIE BEGIN schema=1 cpu_hz=%d core=%d rev=%u pairs=64 samples=%d idf=%s lanes=%s\n",
               esp_clk_cpu_freq(), esp_cpu_get_core_id(), (unsigned)chip.revision, SAMPLES, esp_get_idf_version(),
               correct ? "ok" : "fail");
        if (!correct) {
            printf("P4PIE FAIL lanes\n");
            fflush(stdout);
            return;
        }
        for (unsigned i = 0; i < sizeof(probes) / sizeof(probes[0]); ++i) {
            uint32_t dep[SAMPLES], ind[SAMPLES];
            probes[i].dependent(input);
            probes[i].independent(input);
            for (unsigned sample = 0; sample < SAMPLES; ++sample) {
                if (sample % 2) {
                    ind[sample] = probes[i].independent(input);
                    dep[sample] = probes[i].dependent(input);
                } else {
                    dep[sample] = probes[i].dependent(input);
                    ind[sample] = probes[i].independent(input);
                }
            }
            printf("P4PIE CASE %s dep=", probes[i].name);
            print_samples(dep);
            printf(" ind=");
            print_samples(ind);
            putchar('\n');
        }
        puts("P4PIE END");
        fflush(stdout);
        vTaskDelay(pdMS_TO_TICKS(3000));
    }
}
