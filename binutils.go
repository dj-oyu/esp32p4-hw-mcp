package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const arch = "rv32imafc_zicsr_zifencei_xespv2p2_xesploop1p0"
const prefix = "riscv32-esp-elf-"

var sourceLine = regexp.MustCompile(`^(?:(?:[A-Za-z_][A-Za-z0-9_]*|[0-9]+):\s*)?(?:[A-Za-z][A-Za-z0-9_.]*(?:[ \t]+[A-Za-z0-9_,.()+% \t+-]+)?)?$`)
var disassembly = regexp.MustCompile(`(?m)^[ \t]*([0-9a-f]+):[ \t]+([0-9a-f]{4}|[0-9a-f]{8})[ \t]+([^\r\n]+)\r?$`)
var relocations = regexp.MustCompile(`(?m)^[ \t]*[0-9a-f]+:[ \t]+R_RISCV_\S+[ \t]+\S+`)

func run(ctx context.Context, dir, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out[:min(12000, len(out))])))
	}
	return out, nil
}

type decoded struct {
	Offset int    `json:"offset"`
	Word   string `json:"word"`
	Size   int    `json:"size_bytes"`
	Op     string `json:"mnemonic"`
	Args   string `json:"operands"`
}

func assemble(ctx context.Context, as, objdump, source string) ([]decoded, []string, error) {
	dir, err := os.MkdirTemp("", "esp32p4-mcp-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "input.s"), []byte(".text\n"+source+"\n"), 0600); err != nil {
		return nil, nil, err
	}
	if _, err := run(ctx, dir, as, "-march="+arch, "-mabi=ilp32f", "-o", "input.o", "input.s"); err != nil {
		return nil, nil, err
	}
	out, err := run(ctx, dir, objdump, "-dr", "-M", "no-aliases,numeric", "input.o")
	if err != nil {
		return nil, nil, err
	}
	words, relocs := []decoded{}, []string{}
	for _, match := range disassembly.FindAllStringSubmatch(string(out), -1) {
		offset, _ := strconv.ParseUint(match[1], 16, 32)
		op, args := splitASM(match[3])
		words = append(words, decoded{int(offset), "0x" + match[2], len(match[2]) / 2, op, strings.Join(args, ",")})
	}
	for _, line := range relocations.FindAllString(string(out), -1) {
		relocs = append(relocs, strings.TrimSpace(line))
	}
	return words, relocs, nil
}

var binutilsStatus = sync.OnceValue(func() object {
	var paths []string
	if bins := os.Getenv("ESP32P4_TOOLCHAIN_BIN"); bins != "" {
		paths = []string{bins}
	} else {
		paths = filepath.SplitList(os.Getenv("PATH"))
		home, _ := os.UserHomeDir()
		roots := []string{os.Getenv("IDF_TOOLS_PATH"), filepath.Join(home, ".espressif")}
		if runtime.GOOS == "windows" {
			roots = append(roots, `C:\Espressif`)
		}
		for _, root := range roots {
			if root != "" {
				matches, _ := filepath.Glob(filepath.Join(root, "tools", "riscv32-esp-elf", "*", "riscv32-esp-elf", "bin"))
				slices.Reverse(matches)
				paths = append(paths, matches...)
			}
		}
	}
	seen, errorsByPath := map[string]bool{}, []object{}
	ctx := context.Background()
	for _, dir := range paths {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		absolute, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		as, err := exec.LookPath(filepath.Join(absolute, prefix+"as"))
		if err != nil {
			continue
		}
		obj, err := exec.LookPath(filepath.Join(absolute, prefix+"objdump"))
		if err != nil {
			continue
		}
		version, err := run(ctx, "", as, "--version")
		if err == nil {
			var probe []decoded
			probe, _, err = assemble(ctx, as, obj, "esp.vadd.s16 q0, q1, q2")
			if err == nil && (len(probe) != 1 || probe[0].Op != "esp.vadd.s16") {
				err = errors.New("objdump did not recognize the Xespv2p2 probe instruction")
			}
		}
		if err == nil {
			first, _, _ := strings.Cut(string(version), "\n")
			return object{"available": true, "assembler": as, "objdump": obj, "version": strings.TrimSpace(first), "arch": arch}
		}
		errorsByPath = append(errorsByPath, object{"directory": dir, "error": err.Error()})
	}
	return object{"available": false, "arch": arch, "errors": errorsByPath, "hint": "Install Espressif's ESP32-P4 toolchain through ESP-IDF or set ESP32P4_TOOLCHAIN_BIN."}
})

func cleanASM(snippet string) (string, error) {
	if len(snippet) > 16000 {
		return "", errors.New("assembly is limited to 16000 characters")
	}
	lines := strings.Split(snippet, "\n")
	for i, line := range lines {
		line, _, _ = strings.Cut(line, "#")
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		if !sourceLine.MatchString(line) {
			return "", errors.New("use instructions and plain labels. Assembler directives and macros are unsupported")
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n"), nil
}

func checkASM(ctx context.Context, source string, raw *uint32) (object, []decoded, []string) {
	status := binutilsStatus()
	result := object{"ok": false, "toolchain": status}
	if !boolean(status, "available", false) {
		result["error"] = "ESP32-P4 binutils unavailable"
		return result, nil, nil
	}
	var err error
	if raw != nil {
		width := 2
		if *raw&3 == 3 {
			width = 4
		}
		source = fmt.Sprintf(".insn %d, %#x", width, *raw)
	} else {
		source, err = cleanASM(source)
	}
	if err == nil {
		var decodedWords []decoded
		var relocs []string
		decodedWords, relocs, err = assemble(ctx, str(status, "assembler"), str(status, "objdump"), source)
		if err == nil {
			result["ok"], result["instructions"], result["relocations"] = len(decodedWords) != 0, decodedWords, relocs
			return result, decodedWords, relocs
		}
	}
	result["error"] = err.Error()
	return result, nil, nil
}

func word(value any) (uint32, error) {
	switch value := value.(type) {
	case string:
		chunk := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), "0x")
		n, err := strconv.ParseUint(chunk, 16, 32)
		if err == nil {
			return uint32(n), nil
		}
	case float64:
		if value >= 0 && value <= math.MaxUint32 && value == math.Trunc(value) {
			return uint32(value), nil
		}
	}
	return 0, errors.New("expected an unsigned 16-bit or 32-bit instruction word")
}

func (s *service) binutilsTool(ctx context.Context, name string, a object) object {
	switch name {
	case "toolchain_status":
		return binutilsStatus()
	case "check_asm":
		expected := []uint32{}
		for _, v := range items(a, "expected_words") {
			n, err := word(v)
			if err != nil {
				return object{"ok": false, "error": err.Error()}
			}
			expected = append(expected, n)
		}
		result, decodedWords, relocs := checkASM(ctx, str(a, "snippet"), nil)
		if boolean(result, "ok", false) && a["expected_words"] != nil {
			if len(relocs) > 0 {
				result["matches_expected"] = nil
			} else {
				actual := []uint32{}
				for _, d := range decodedWords {
					n, _ := word(d.Word)
					actual = append(actual, n)
				}
				result["matches_expected"] = slices.Equal(expected, actual)
			}
		}
		return result
	case "decode_instruction":
		n, err := word(a["word"])
		if err != nil || (n&3 != 3 && n > 0xffff) || n&0x3f == 0x3f {
			return object{"ok": false, "error": "Expected one 16-bit or 32-bit RISC-V instruction word."}
		}
		result, words, _ := checkASM(ctx, "", &n)
		if len(words) > 0 {
			result["recognized"] = len(words) == 1 && !strings.HasPrefix(words[0].Op, ".")
			if row := s.lookup(words[0].Op); row != nil {
				result["citation"] = cite(num(row, "format_page", 0))
			}
		}
		return result
	default:
		query := str(a, "name")
		row := s.lookup(query)
		if row == nil {
			return object{"found": false, "name": query}
		}
		source := str(a, "assembly")
		if source == "" {
			source = sample(row)
		}
		checked, words, relocs := checkASM(ctx, source, nil)
		result := object{"found": true, "assembly": source, "syntax": row["syntax"], "fields": fields(row),
			"citation": cite(num(row, "format_page", 0)), "assembler": checked}
		if len(words) == 1 && len(relocs) == 0 {
			item := words[0]
			if item.Size == 4 && strings.ToUpper(item.Op) == str(row, "name") {
				n, _ := word(item.Word)
				result["comparison"] = compare(row, strings.Split(item.Args, ","), n)
			} else {
				result["reason"] = "Disassembly differs from the requested 32-bit mnemonic."
			}
		}
		return result
	}
}
