package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var pdfPages struct {
	sync.Mutex
	pages []string
}

func manualPages() ([]string, error) {
	pdfPages.Lock()
	defer pdfPages.Unlock()
	if pdfPages.pages == nil {
		pages, err := readManualPDF()
		if err != nil {
			return nil, err
		}
		pdfPages.pages = pages
	}
	return pdfPages.pages, nil
}

func clearManualPDF() {
	pdfPages.Lock()
	defer pdfPages.Unlock()
	pdfPages.pages = nil
}

func readManualPDF() ([]string, error) {
	path := os.Getenv("ESP32P4_TRM_PDF")
	if path == "" {
		return nil, errors.New("set ESP32P4_TRM_PDF to the pinned TRM v1.0 PDF or ESP32P4_TRM_CORPUS to a generated corpus")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	digest := sha256.New()
	if _, err = io.Copy(digest, f); err != nil {
		return nil, err
	}
	if actual := fmt.Sprintf("%x", digest.Sum(nil)); actual != trmHash {
		return nil, fmt.Errorf("expected TRM v1.0 SHA-256 %s, got %s", trmHash, actual)
	}
	pdfText, err := exec.LookPath("pdftotext")
	if err != nil {
		return nil, errors.New("install Poppler pdftotext to enable TRM text search")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	body, err := exec.CommandContext(ctx, pdfText, "-layout", "-enc", "UTF-8", path, "-").Output()
	if err != nil {
		return nil, fmt.Errorf("read TRM with pdftotext: %w", err)
	}
	return strings.Split(strings.TrimSuffix(string(body), "\f"), "\f"), nil
}

const manualPageCount = 3764

// visitManual streams the compressed corpus so completed queries leave no page cache.
func visitManual(ctx context.Context, first, last int, visit func(int, string)) error {
	if first < 1 || last > manualPageCount || first > last {
		return fmt.Errorf("Valid printed page numbers are 1 to %d.", manualPageCount)
	}
	path := os.Getenv("ESP32P4_TRM_CORPUS")
	if path == "" {
		pages, err := manualPages()
		if err != nil {
			return err
		}
		if last > len(pages) {
			return errors.New("PDF page count differs from the pinned manual")
		}
		for page := first; page <= last; page++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			visit(page, pages[page-1])
		}
		return nil
	}
	return readCorpus(ctx, path, first, last, visit)
}

func readCorpus(ctx context.Context, path string, first, last int, visit func(int, string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	uncompressed, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer uncompressed.Close()
	decoder := json.NewDecoder(io.LimitReader(uncompressed, 128<<20))
	expect := func(want json.Delim) error {
		got, err := decoder.Token()
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("expected corpus delimiter %q", want)
		}
		return nil
	}
	if err := expect('{'); err != nil {
		return err
	}
	source := ""
	page := 0
	var seenPages bool
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		switch key {
		case "source_sha256":
			if err := decoder.Decode(&source); err != nil {
				return err
			}
		case "pages":
			if seenPages {
				return errors.New("duplicate pages field in corpus")
			}
			seenPages = true
			if err := expect('['); err != nil {
				return err
			}
			for decoder.More() {
				if err := ctx.Err(); err != nil {
					return err
				}
				var body string
				if err := decoder.Decode(&body); err != nil {
					return err
				}
				page++
				if page >= first && page <= last {
					visit(page, body)
				}
			}
			if err := expect(']'); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown corpus field %q", key)
		}
	}
	if err := expect('}'); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("invalid trailing data in corpus")
	}
	if source != trmHash || page != manualPageCount {
		return errors.New("corpus did not identify the pinned ESP32-P4 TRM v1.0")
	}
	return nil
}

type manualMatch struct {
	page, score int
	excerpt     string
}

func corpusTool(ctx context.Context, name string, a object) object {
	query := strings.Fields(strings.ToLower(str(a, "query")))
	if name == "search_manual" && len(query) == 0 {
		return object{"found": false, "reason": "Specify a nonempty query."}
	}
	if name == "get_page" {
		page := num(a, "page", 0)
		var body string
		if err := visitManual(ctx, page, page, func(_ int, text string) { body = text }); err != nil {
			return object{"found": false, "reason": err.Error()}
		}
		return object{"found": true, "text": strings.TrimSpace(body), "citation": cite(page)}
	}
	limit := min(30, max(1, num(a, "limit", 10)))
	matches := make([]manualMatch, 0, limit)
	total := 0
	phrase := strings.Join(query, " ")
	width := min(1000, max(1, num(a, "context_chars", 160)))
	err := visitManual(ctx, 1, manualPageCount, func(page int, body string) {
		// Each term is a single word. Normalizing whitespace cannot introduce a new match.
		rawFolded := strings.ToLower(body)
		for _, term := range query {
			if !strings.Contains(rawFolded, term) {
				return
			}
		}
		var normalized strings.Builder
		normalized.Grow(len(body))
		for part := range strings.FieldsSeq(body) {
			if normalized.Len() != 0 {
				normalized.WriteByte(' ')
			}
			normalized.WriteString(part)
		}
		text := normalized.String()
		folded := strings.ToLower(text)
		pos := 0
		for _, term := range query {
			pos = max(pos, strings.Index(folded, term))
		}
		total++
		score := strings.Count(folded, phrase)
		if len(matches) == limit && score <= matches[limit-1].score {
			return
		}
		if at := strings.Index(folded, phrase); at >= 0 {
			pos = at
		}
		// Poppler emits UTF-8. Slicing boundaries are adjusted to whole characters.
		from, to := max(0, min(len(text), pos-width)), min(len(text), pos+len(phrase)+width)
		for from < len(text) && text[from]&0xc0 == 0x80 {
			from++
		}
		for to < len(text) && text[to]&0xc0 == 0x80 {
			to++
		}
		match := manualMatch{page, score, strings.Clone(text[min(from, to):to])}
		if len(matches) < limit {
			matches = append(matches, match)
		} else {
			matches[limit-1] = match
		}
		sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	})
	if err != nil {
		return object{"found": false, "reason": err.Error()}
	}
	out := []object{}
	for _, match := range matches {
		out = append(out, object{"citation": cite(match.page), "excerpt": match.excerpt})
	}
	return object{"found": total > 0, "total": total, "matches": out}
}

var heading = regexp.MustCompile(`(?m)^[ \t]*4\.7\.2\.\d+[ \t]+(ESP\.[A-Z0-9.]+)[ \t]*$`)
var sectionHeader = regexp.MustCompile(`(?m)^[ \t]*(Description|Operation|Schedule|Format|Operands[ \t]+Use[ \t]+Def)[ \t]*$`)

func instructionText(ctx context.Context, row object) object {
	start, end := num(row, "page", 0), num(row, "last_page", 0)
	var text strings.Builder
	err := visitManual(ctx, start, end, func(_ int, page string) {
		for _, line := range strings.Split(page, "\n") {
			t := strings.TrimSpace(line)
			if !strings.HasPrefix(t, "Chapter 4") && !strings.HasPrefix(t, "Espressif Systems") && !strings.HasPrefix(t, "Submit Documentation Feedback") {
				text.WriteString(line + "\n")
			}
		}
	})
	if err != nil {
		return object{"available": false, "reason": err.Error()}
	}
	body := text.String()
	for _, p := range heading.FindAllStringSubmatchIndex(body, -1) {
		if body[p[2]:p[3]] != str(row, "name") {
			continue
		}
		body = body[p[1]:]
		if next := heading.FindStringIndex(body); next != nil {
			body = body[:next[0]]
		}
		sections := sectionHeader.FindAllStringSubmatchIndex(body, -1)
		result := object{"available": false, "citation": cite(start, end)}
		for i, p := range sections {
			label := strings.ToLower(body[p[2]:p[3]])
			if label != "description" && label != "operation" {
				continue
			}
			end := len(body)
			if i+1 < len(sections) {
				end = sections[i+1][0]
			}
			result[label] = strings.TrimSpace(body[p[1]:end])
			result["available"] = true
		}
		return result
	}
	return object{"available": false, "reason": "Instruction heading unavailable in local text."}
}

var timingBegin = regexp.MustCompile(`P4PIE BEGIN schema=1 cpu_hz=(\d+) core=(\d+) rev=(\d+) pairs=64 samples=31 idf=(\S+) lanes=(ok|fail)\s*$`)
var timingCase = regexp.MustCompile(`P4PIE CASE (\w+) dep=([0-9,]+) ind=([0-9,]+)\s*$`)
var timingCases = []struct {
	name, producer           string
	distance, expected, page int
}{
	{"load_add_d1", "ESP.VLD.128.IP", 1, 1, 582},
	{"load_add_d2", "ESP.VLD.128.IP", 2, 0, 582},
	{"add_add_d1", "ESP.VADD.S16", 1, 0, 354},
	{"mul_add_d1", "ESP.VMUL.S16", 1, 1, 409},
	{"mul_add_d2", "ESP.VMUL.S16", 2, 0, 409},
}

type timingFrame struct {
	meta     []string
	samples  map[string][2][]uint32
	complete bool
}

func sampleSeries(text string) ([]uint32, uint32, int, bool) {
	parts := strings.Split(text, ",")
	if len(parts) != 31 {
		return nil, 0, 0, false
	}
	vals := make([]uint32, 0, 31)
	lowest, count := uint32(^uint32(0)), 0
	for _, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || n < 64 {
			return nil, 0, 0, false
		}
		v := uint32(n)
		vals = append(vals, v)
		if v < lowest {
			lowest, count = v, 1
		} else if v == lowest {
			count++
		}
	}
	return vals, lowest, count, true
}

func parseCapture(raw []byte, query string) (object, error) {
	var frame, last *timingFrame
	for _, line := range strings.Split(string(raw), "\n") {
		if match := timingBegin.FindStringSubmatch(line); match != nil {
			frame = &timingFrame{meta: match, samples: map[string][2][]uint32{}}
		} else if frame != nil {
			switch {
			case strings.HasSuffix(strings.TrimSpace(line), "P4PIE FAIL lanes"):
				last, frame = frame, nil
			case strings.HasSuffix(strings.TrimSpace(line), "P4PIE END"):
				frame.complete = len(frame.samples) == len(timingCases)
				last, frame = frame, nil
			default:
				match := timingCase.FindStringSubmatch(line)
				if match == nil {
					continue
				}
				_, duplicate := frame.samples[match[1]]
				known := false
				for _, c := range timingCases {
					known = known || c.name == match[1]
				}
				dep, _, _, ok1 := sampleSeries(match[2])
				ind, _, _, ok2 := sampleSeries(match[3])
				if duplicate || !known || !ok1 || !ok2 {
					frame = nil
					continue
				}
				frame.samples[match[1]] = [2][]uint32{dep, ind}
			}
		}
	}
	if last == nil {
		return nil, errors.New("no complete ESP32-P4 PIE probe frame in capture")
	}
	if last.meta[5] != "ok" {
		return nil, errors.New("PIE vector lane verification failed")
	}
	hz, _ := strconv.Atoi(last.meta[1])
	if !last.complete || hz == 0 {
		return nil, errors.New("incomplete probe frame or missing CPU clock metadata")
	}
	core, _ := strconv.Atoi(last.meta[2])
	revision, _ := strconv.Atoi(last.meta[3])
	cases := []object{}
	valid := true
	for i, c := range timingCases {
		dep, ind := last.samples[c.name][0], last.samples[c.name][1]
		minD, minI := ^uint32(0), ^uint32(0)
		for j := range dep {
			minD = min(minD, dep[j])
			minI = min(minI, ind[j])
		}
		countD, countI := 0, 0
		for j := range dep {
			if dep[j] == minD {
				countD++
			}
			if ind[j] == minI {
				countI++
			}
		}
		delta := float64(int64(minD)-int64(minI)) / 64
		match := delta >= float64(c.expected)-0.25 && delta <= float64(c.expected)+0.25
		support := min(countD, countI)
		if i < 3 {
			valid = valid && match && support >= 2
		}
		if query == "" || strings.Contains(strings.TrimPrefix(c.producer, "ESP."), query) || strings.Contains("VADD.S16", query) {
			cases = append(cases, object{"case": c.name, "producer": c.producer, "consumer": "ESP.VADD.S16", "distance": c.distance,
				"min_dependent_cycles": minD, "min_independent_cycles": minI, "dependent_samples": dep, "independent_samples": ind,
				"min_support": support, "predicted_stall_cycles_per_pair": c.expected, "measured_stall_cycles_per_pair": delta, "prediction_matches": match,
				"producer_citation": cite(c.page), "consumer_citation": cite(354), "rule_citation": cite(232)})
		}
	}
	return object{"available": true, "target": "esp32p4", "valid": valid, "capture_sha256": fmt.Sprintf("%x", sha256.Sum256(raw)),
		"validity_rule": "Lane check, three TRM anchors within 0.25 cycles per pair, and two samples at each anchor minimum.",
		"idf":           last.meta[4], "cpu_hz": hz, "core": core, "revision": revision, "pairs_per_sample": 64, "samples_per_case": 31, "cases": cases}, nil
}

func measuredTiming(a object) object {
	name, path := str(a, "instruction"), os.Getenv("ESP32P4_TIMING_LOG")
	if path == "" {
		return object{"available": false, "instruction": name, "reason": "P4 timing measurements are unavailable. Set ESP32P4_TIMING_LOG to a hardware probe capture."}
	}
	f, err := os.Open(path)
	if err != nil {
		return object{"available": false, "instruction": name, "reason": err.Error()}
	}
	defer f.Close()
	const maxLog = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(f, maxLog+1))
	if err == nil && len(raw) > maxLog {
		err = errors.New("capture exceeds 16 MiB")
	}
	if err == nil {
		var result object
		result, err = parseCapture(raw, strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(name)), "ESP."))
		if err == nil {
			return result
		}
	}
	return object{"available": false, "instruction": name, "reason": err.Error()}
}
