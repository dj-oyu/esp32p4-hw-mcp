package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var role = regexp.MustCompile(`^(q[uvxywz]|r(s[0-9]+|sd|d))$`)
var qreg = regexp.MustCompile(`^q[0-7]$`)
var bitField = regexp.MustCompile(`^(\w+)\[(\d+)(?::(\d+))?\]$`)
var gpr = func() map[string]int {
	out := map[string]int{"fp": 8}
	for n, name := range strings.Fields("zero ra sp gp tp t0 t1 t2 s0 s1 a0 a1 a2 a3 a4 a5 a6 a7 s2 s3 s4 s5 s6 s7 s8 s9 s10 s11 t3 t4 t5 t6") {
		out[name], out[fmt.Sprintf("x%d", n)] = n, n
	}
	return out
}()

func splitASM(line string) (string, []string) {
	line, _, _ = strings.Cut(line, "#")
	line, _, _ = strings.Cut(line, "//")
	line = strings.TrimSpace(line)
	tokens := strings.Fields(line)
	if len(tokens) == 0 {
		return "", nil
	}
	if len(tokens) == 1 {
		return tokens[0], nil
	}
	args := strings.Split(strings.TrimSpace(strings.TrimPrefix(line, tokens[0])), ",")
	for i := range args {
		args[i] = strings.ToLower(strings.TrimSpace(args[i]))
	}
	return tokens[0], args
}

func operands(row object) []string {
	_, values := splitASM(str(row, "syntax"))
	return values
}

type field struct {
	MSB   int    `json:"msb"`
	LSB   int    `json:"lsb"`
	Label string `json:"field"`
}

func fields(row object) []field {
	out, high := []field{}, 31
	for _, item := range items(row, "format") {
		pair := item.([]any)
		width := int(pair[1].(float64))
		out = append(out, field{high, high - width + 1, pair[0].(string)})
		high -= width
	}
	return out
}

func sample(row object) string {
	args := []string{}
	q := 0
	fixed := map[string]string{"rs0": "a3", "rs1": "a0", "rs2": "a1", "rd": "a2", "rsd": "a2", "sat": "sat", "rm": "dyn"}
	for _, key := range operands(row) {
		if strings.HasPrefix(key, "q") {
			args = append(args, fmt.Sprintf("q%d", q))
			q++
		} else if value := fixed[key]; value != "" {
			args = append(args, value)
		} else {
			args = append(args, "0")
		}
	}
	return strings.TrimSpace(strings.ToLower(str(row, "name")) + " " + strings.Join(args, ", "))
}

func operandValues(row object, values []string) map[string]int {
	out := map[string]int{}
	for i, key := range operands(row) {
		if i >= len(values) {
			break
		}
		token := strings.TrimSpace(values[i])
		n, ok := gpr[token]
		switch {
		case ok:
		case qreg.MatchString(token):
			n = int(token[1] - '0')
		case key == "sat":
			n, ok = map[string]int{"sat": 1, "trunc": 0}[token]
			if !ok {
				continue
			}
		case key == "rm":
			n, ok = map[string]int{"rdn": 0, "rup": 1, "raz": 2, "rtz": 3, "rne": 6, "dyn": 7}[token]
			if !ok {
				continue
			}
		default:
			var err error
			n, err = strconv.Atoi(token)
			if err != nil {
				v, err := strconv.ParseInt(token, 0, 32)
				if err != nil {
					continue
				}
				n = int(v)
			}
		}
		if suffix, yes := strings.CutPrefix(key, "imm"); yes {
			step, _ := strconv.Atoi(suffix)
			step = num(asObject(asObject(row["immediates"])[key]), "step", step)
			if step == 0 || n%step != 0 {
				continue
			}
			n /= step
		}
		out[key] = n
	}
	return out
}

func compare(row object, values []string, actual uint32) object {
	bound := operandValues(row, values)
	var known, expected uint32
	missing := map[string]bool{}
	for _, f := range fields(row) {
		if parts := bitField.FindStringSubmatch(f.Label); parts != nil {
			value, ok := bound[strings.ToLower(parts[1])]
			if !ok {
				missing[parts[1]] = true
				continue
			}
			low := parts[3]
			if low == "" {
				low = parts[2]
			}
			shift, _ := strconv.Atoi(low)
			mask := uint32(1)<<(f.MSB-f.LSB+1) - 1
			known |= mask << f.LSB
			expected |= (uint32(value>>shift) & mask) << f.LSB
		} else {
			i := f.MSB
			for _, bit := range f.Label {
				if bit == '0' || bit == '1' {
					known |= 1 << i
				}
				if bit == '1' {
					expected |= 1 << i
				}
				i--
			}
		}
	}
	var matches any = true
	differences, unresolved := []int{}, []string{}
	for name := range missing {
		unresolved = append(unresolved, name)
	}
	sort.Strings(unresolved)
	for i := 31; i >= 0; i-- {
		if (expected^actual)&known&(1<<i) != 0 {
			differences = append(differences, i)
		}
	}
	if len(differences) != 0 {
		matches = false
	} else if len(unresolved) != 0 {
		matches = nil
	}
	return object{"known_mask": fmt.Sprintf("0x%08x", known), "manual_word_with_unknown_bits_zero": fmt.Sprintf("0x%08x", expected),
		"different_bits": differences, "unresolved_fields": unresolved, "matches": matches}
}

func (s *service) analyze(a object) object {
	type writer struct{ index, issue, stage int }
	previous := map[string]writer{}
	steps := []object{}
	issue, total := 0, 0
	complete := true
	input := items(a, "instructions")
	if len(input) > 1000 {
		return object{"complete": false, "reason": "Provide up to 1000 assembly instructions."}
	}
	for index, item := range input {
		line, _ := item.(string)
		op, values := splitASM(line)
		if op == "" {
			continue
		}
		row := s.lookup(op)
		schedule := asObject(row["schedule"])
		names := operands(row)
		bindings := map[string]string{}
		for i, value := range values {
			if i < len(names) {
				bindings[names[i]] = value
			}
		}
		keys := []string{}
		for k := range schedule {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		wait, deps, missing := 0, []object{}, []string{}
		writes := map[string]writer{}
		if len(keys) == 0 || len(values) > len(names) {
			missing = append(missing, "instruction schedule")
		} else {
			for _, label := range keys {
				register := label
				if role.MatchString(label) {
					register = bindings[label]
					if n, ok := gpr[register]; ok && strings.HasPrefix(label, "r") {
						register = fmt.Sprintf("x%d", n)
					} else if !strings.HasPrefix(label, "q") || !qreg.MatchString(register) {
						missing = append(missing, label)
						continue
					}
				} else if label == "SAR_BYTES" {
					register = "SAR_BYTE"
				}
				stage := asObject(schedule[label])
				if last, ok := previous[register]; ok && num(stage, "use", -1) >= 0 {
					use := num(stage, "use", -1)
					delay := max(0, last.issue+max(last.stage-use+1, 0)-issue)
					deps = append(deps, object{"register": register, "producer": last.index, "use": use,
						"def": last.stage, "stall_cycles_at_earliest_issue": delay})
					wait = max(wait, delay)
				}
				if def := num(stage, "def", -1); def >= 0 {
					writes[register] = writer{index, 0, def}
				}
			}
		}
		if len(missing) != 0 {
			complete = false
			clear(previous)
			steps = append(steps, object{"index": index, "assembly": line, "unresolved": missing, "stall_cycles": nil})
			issue++
			continue
		}
		issue, total = issue+wait, total+wait
		step := object{"index": index, "assembly": line, "issue_cycle": nil, "stall_cycles": wait,
			"citation": cite(num(row, "schedule_page", 0))}
		if complete {
			step["issue_cycle"] = issue
		}
		if boolean(a, "include_pairs", true) {
			step["dependencies"] = deps
		}
		steps = append(steps, step)
		for reg, entry := range writes {
			entry.issue = issue
			previous[reg] = entry
		}
		issue++
	}
	result := object{"complete": complete, "instructions": steps, "data_stall_cycles": nil,
		"unmodeled": []string{"resource conflicts", "control hazards", "memory-system latency"}, "citation": cite(232, 234)}
	if complete {
		result["data_stall_cycles"] = total
	}
	return result
}

func (s *service) errata(query string) object {
	query = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(query)), "ESP.")
	overview := object{}
	for key, v := range s.audit {
		if list, ok := v.([]any); ok {
			overview[key] = len(list)
		} else {
			overview[key] = v
		}
	}
	mismatches, ranges, conflicts := []object{}, []object{}, []object{}
	for _, v := range items(s.audit, "mismatches") {
		r := asObject(v)
		if strings.Contains(strings.TrimPrefix(str(r, "name"), "ESP."), query) {
			mismatches = append(mismatches, cited(r))
		}
	}
	for _, r := range s.ref.Instructions {
		if !strings.Contains(strings.TrimPrefix(str(r, "name"), "ESP."), query) {
			continue
		}
		args, missing := map[string]bool{}, []string{}
		for _, key := range operands(r) {
			args[key] = true
		}
		for key := range asObject(r["schedule"]) {
			if role.MatchString(key) && !args[key] {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			conflicts = append(conflicts, object{"name": r["name"], "schedule_operands_missing_from_syntax": missing,
				"citation": cite(num(r, "schedule_page", 0))})
		}
	}
	if query == "" {
		for _, r := range s.ref.Peripherals {
			if !boolean(r, "consistent", false) {
				ranges = append(ranges, cited(r))
			}
		}
	}
	return object{"instruction_mismatches": mismatches, "audit": overview, "address_ranges": ranges, "schedule_conflicts": conflicts}
}

func (s *service) pieTool(ctx context.Context, name string, a object) object {
	query := str(a, "name")
	switch name {
	case "analyze_sequence":
		return s.analyze(a)
	case "manual_errata":
		return s.errata(str(a, "instruction"))
	case "list_instructions":
		prefix := strings.ToUpper(strings.TrimSpace(str(a, "prefix")))
		if prefix != "" && !strings.HasPrefix(prefix, "ESP") {
			prefix = "ESP." + prefix
		}
		list := []object{}
		for _, row := range s.ref.Instructions {
			if strings.HasPrefix(str(row, "name"), prefix) {
				list = append(list, object{"name": row["name"], "syntax": row["syntax"], "citation": cite(num(row, "page", 0))})
			}
		}
		start := max(0, num(a, "offset", 0))
		return object{"total": len(list), "offset": start, "instructions": paginate(list, start, num(a, "limit", 50))}
	case "instruction_pipeline":
		if row := s.lookup(query); row != nil {
			return object{"found": true, "name": row["name"], "schedule": row["schedule"], "citation": cite(num(row, "schedule_page", 0)),
				"stage_names": object{"0": "D", "1": "E", "2": "M", "3": "W"}}
		}
		return object{"found": false, "name": query, "citation": cite(232, 234)}
	default:
		row := s.lookup(query)
		if row == nil {
			return object{"found": false, "name": query, "citation": cite(236, 634)}
		}
		out := cited(row)
		out["found"], out["format"] = true, fields(row)
		out["schedule_citation"] = cite(num(row, "schedule_page", 0))
		out["format_citation"] = cite(num(row, "format_page", 0))
		if boolean(a, "include_manual_text", false) {
			out["manual_text"] = instructionText(ctx, row)
		}
		return out
	}
}
