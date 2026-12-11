package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const version = "0.1.2"
const trmURL = "https://www.espressif.com/sites/default/files/documentation/esp32-p4_technical_reference_manual_en.pdf"
const trmHash = "450106914993dba38d84fb2717c2ba75380d5fa2885dcd08fd62479d3c3aec59"
const idfRev = "8c19b156084a0753687347cca1f5355782893533"

type object map[string]any

//go:embed esp32p4_hw_mcp/data/trm.json
var trmJSON []byte

//go:embed esp32p4_hw_mcp/data/encoding_audit.json
var auditJSON []byte

//go:embed esp32p4_hw_mcp/data/tools.json
var toolJSON []byte

type reference struct {
	Instructions []object
	Registers    []object
	Peripherals  []object
	Media        []object
}

type service struct {
	dataMu       sync.Mutex
	ref          reference
	instructions map[string]object
	audit        object
	tools        []*mcp.Tool
}

func newService() (*service, error) {
	s := &service{}
	if err := json.Unmarshal(toolJSON, &s.tools); err != nil {
		return nil, err
	}
	if err := s.loadData(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *service) loadData() error {
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	if s.instructions != nil {
		return nil
	}
	var ref reference
	var audit object
	if err := json.Unmarshal(trmJSON, &ref); err != nil {
		return err
	}
	if err := json.Unmarshal(auditJSON, &audit); err != nil {
		return err
	}
	instructions := make(map[string]object, len(ref.Instructions))
	for _, row := range ref.Instructions {
		instructions[str(row, "name")] = row
	}
	s.ref, s.audit, s.instructions = ref, audit, instructions
	return nil
}

func (s *service) releaseIdleMemory() {
	s.dataMu.Lock()
	s.ref, s.audit, s.instructions = reference{}, nil, nil
	s.dataMu.Unlock()
	clearManualPDF()
	debug.FreeOSMemory()
}

func str(o object, key string) string {
	v, _ := o[key].(string)
	return v
}

func num(o object, key string, fallback int) int {
	if v, ok := o[key].(float64); ok {
		return int(v)
	}
	return fallback
}

func boolean(o object, key string, fallback bool) bool {
	if v, ok := o[key].(bool); ok {
		return v
	}
	return fallback
}

func items(o object, key string) []any {
	v, _ := o[key].([]any)
	return v
}

func asObject(v any) object {
	o, _ := v.(map[string]any)
	return o
}

func trm() object {
	return object{"document": "ESP32-P4 Technical Reference Manual", "version": "1.0", "sha256": trmHash, "url": trmURL}
}

func cite(page int, end ...int) object {
	result := trm()
	result["page"], result["page_url"] = page, fmt.Sprintf("%s#page=%d", trmURL, page)
	if len(end) != 0 && end[0] > page {
		result["last_page"] = end[0]
	}
	return result
}

func cited(row object) object {
	result := object{}
	for k, v := range row {
		if k != "page" && k != "last_page" {
			result[k] = v
		}
	}
	result["citation"] = cite(num(row, "page", 0), num(row, "last_page", 0))
	return result
}

func idfSource() object {
	return object{"document": "ESP-IDF ESP32-P4 SoC register bases", "revision": idfRev,
		"url": "https://github.com/espressif/esp-idf/blob/" + idfRev + "/components/soc/esp32p4/register/hw_ver3/soc/reg_base.h"}
}

func (s *service) lookup(name string) object {
	key := strings.ToUpper(strings.TrimSpace(name))
	if row := s.instructions[key]; row != nil {
		return row
	}
	return s.instructions["ESP."+key]
}

func (s *service) registry(counts bool) object {
	result := object{"target": "ESP32-P4", "extension": "Xespv2p2", "source": trm(),
		"local_pdf_configured": os.Getenv("ESP32P4_TRM_PDF") != "" || os.Getenv("ESP32P4_TRM_CORPUS") != "", "timing_capture_configured": os.Getenv("ESP32P4_TIMING_LOG") != "",
		"routes": object{
			"instructions": []string{"get_instruction", "list_instructions", "instruction_pipeline", "analyze_sequence", "instruction_encoding"},
			"registers":    []string{"get_register", "list_registers"}, "peripherals": []string{"list_peripherals"},
			"media":     []string{"list_media_blocks", "get_media_block"},
			"binutils":  []string{"check_asm", "decode_instruction", "toolchain_status", "manual_errata"},
			"local_pdf": []string{"search_manual", "get_page"},
		}}
	if counts {
		result["counts"] = object{"instructions": len(s.ref.Instructions), "media": len(s.ref.Media),
			"registers": len(s.ref.Registers), "peripherals": len(s.ref.Peripherals)}
	}
	return result
}

func (s *service) register(row object, includeBase bool) object {
	result := cited(row)
	if page := num(row, "detail_page", 0); page != 0 {
		result["detail_citation"] = cite(page)
	}
	if !includeBase {
		return result
	}
	offset, err := strconv.ParseUint(str(row, "offset"), 0, 32)
	if err != nil {
		return result
	}
	setAddress := func(low uint64, source object) {
		result["base_address"], result["bus_address"], result["base_citation"] =
			fmt.Sprintf("0x%08x", low), fmt.Sprintf("0x%08x", low+offset), source
	}
	source := idfSource()
	switch str(row, "group") {
	case "CSI_BRIDGE":
		source["symbol"] = "DR_REG_CSI_BRG_BASE"
		setAddress(0x5009f800, source)
	case "DSI_BRIDGE":
		source["symbol"] = "DR_REG_DSI_BRG_BASE"
		setAddress(0x500a0800, source)
	default:
		for _, target := range s.ref.Peripherals {
			if str(row, "base_target") != str(target, "target") || !boolean(target, "consistent", false) {
				continue
			}
			low, e1 := strconv.ParseUint(str(target, "low"), 0, 32)
			high, e2 := strconv.ParseUint(str(target, "high"), 0, 32)
			if e1 == nil && e2 == nil && low+offset <= high {
				setAddress(low, cite(num(target, "page", 0)))
			}
			break
		}
	}
	return result
}

func paginate[T any](rows []T, offset, limit int) []T {
	from := min(max(0, offset), len(rows))
	to := min(from+min(100, max(1, limit)), len(rows))
	return rows[from:to]
}

func (s *service) listRegisters(a object) object {
	prefix, section := strings.ToUpper(strings.TrimSpace(str(a, "prefix"))), str(a, "section")
	group := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(str(a, "group"))), "-", "_")
	chapter, offset := num(a, "chapter", 0), max(0, num(a, "offset", 0))
	rows := []object{}
	for _, r := range s.ref.Registers {
		if !strings.HasPrefix(strings.ToUpper(str(r, "name")), prefix) ||
			(chapter != 0 && chapter != num(r, "chapter", 0)) ||
			(section != "" && section != str(r, "section") && !strings.HasPrefix(str(r, "section"), section+".")) ||
			(group != "" && group != str(r, "group") && group != str(r, "block")) {
			continue
		}
		rows = append(rows, r)
	}
	out := []object{}
	for _, r := range paginate(rows, offset, num(a, "limit", 50)) {
		out = append(out, s.register(r, true))
	}
	return object{"total": len(rows), "offset": offset, "registers": out}
}

func (s *service) getRegister(a object) object {
	normalize := func(x string) string { return strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(x)), "_REG") }
	query := normalize(str(a, "name"))
	exact, partial := []object{}, []object{}
	for _, r := range s.ref.Registers {
		if query == "" {
			break
		}
		names := append([]any{r["name"]}, items(r, "aliases")...)
		for _, name := range names {
			text, _ := name.(string)
			text = normalize(text)
			if query == text {
				exact = append(exact, r)
				break
			}
		}
		for _, name := range names {
			if text, ok := name.(string); ok && strings.Contains(normalize(text), query) {
				partial = append(partial, r)
				break
			}
		}
	}
	if len(exact) == 0 {
		exact = partial
	}
	out := []object{}
	for _, r := range paginate(exact, 0, num(a, "limit", 20)) {
		out = append(out, s.register(r, boolean(a, "include_base_guess", true)))
	}
	return object{"found": len(exact) != 0, "total": len(exact), "registers": out}
}

func (s *service) media(a object, list bool) object {
	blocks := []object{}
	if list {
		for _, m := range s.ref.Media {
			r := cited(m)
			delete(r, "sections")
			blocks = append(blocks, r)
		}
		return object{"blocks": blocks}
	}
	name := str(a, "name")
	key := strings.NewReplacer("-", "_", ".", "", " ", "_").Replace(strings.ToUpper(strings.TrimSpace(name)))
	aliases := map[string]string{"CSI": "MIPI_CSI", "DSI": "MIPI_DSI", "DMA2D": "2D_DMA", "LCD": "LCD_CAM",
		"H264_DMA": "H264", "CSI_BRIDGE": "ISP", "DSI_BRIDGE": "MIPI_DSI", "DSI_HOST": "MIPI_DSI"}
	if alias := aliases[key]; alias != "" {
		key = alias
	}
	for _, row := range s.ref.Media {
		if str(row, "name") != key {
			continue
		}
		result, count, targets := cited(row), 0, map[string]bool{}
		for _, reg := range s.ref.Registers {
			if str(reg, "block") == key {
				count++
				targets[str(reg, "base_target")] = true
			}
		}
		peripherals, sections := []object{}, []object{}
		for _, p := range s.ref.Peripherals {
			if targets[str(p, "target")] {
				peripherals = append(peripherals, cited(p))
			}
		}
		for _, item := range items(row, "sections") {
			section := asObject(item)
			if strings.Contains(strings.ToLower(str(section, "title")), strings.ToLower(strings.TrimSpace(str(a, "topic")))) {
				sections = append(sections, cited(section))
			}
		}
		result["found"], result["register_count"], result["register_group"] = true, count, key
		result["peripherals"], result["sections"] = peripherals, sections
		return result
	}
	result := s.media(nil, true)
	result["found"], result["name"] = false, name
	return result
}

func (s *service) call(ctx context.Context, name string, a object) object {
	switch name {
	case "knowledge_routes":
		return s.registry(boolean(a, "include_counts", true))
	case "list_media_blocks", "get_media_block":
		return s.media(a, name == "list_media_blocks")
	case "list_registers":
		return s.listRegisters(a)
	case "get_register":
		return s.getRegister(a)
	case "list_peripherals":
		out := []object{}
		for _, row := range s.ref.Peripherals {
			if strings.Contains(strings.ToLower(str(row, "target")), strings.ToLower(strings.TrimSpace(str(a, "target")))) {
				out = append(out, cited(row))
			}
		}
		return object{"total": len(out), "peripherals": out}
	case "get_instruction", "instruction_pipeline", "list_instructions", "analyze_sequence", "manual_errata":
		return s.pieTool(ctx, name, a)
	case "toolchain_status", "check_asm", "decode_instruction", "instruction_encoding":
		return s.binutilsTool(ctx, name, a)
	case "search_manual", "get_page":
		return corpusTool(ctx, name, a)
	case "measured_timing":
		return measuredTiming(a)
	case "example_measured_semantics":
		return object{"available": false, "instruction": str(a, "instruction"), "reason": "P4 hardware semantics measurements are unavailable."}
	case "measured_costs":
		return object{"available": false, "section": str(a, "section"), "query": str(a, "query"), "reason": "P4 hardware cost measurements are unavailable."}
	case "pie_cost_estimate":
		return object{"available": false, "reason": "P4 calibration is unavailable. Use analyze_sequence for TRM data stalls."}
	default:
		return object{"error": "unknown tool"}
	}
}

func (s *service) server(idle *idleReclaimer) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "esp32p4-hw-mcp", Version: version},
		&mcp.ServerOptions{Instructions: "ESP32-P4 reference for Xespv2p2, media blocks and MMIO. Cite the TRM page or binutils provenance."})
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch method {
			case "tools/call", "resources/read":
				idle.begin()
				defer idle.end()
				if err := s.loadData(); err != nil {
					return nil, err
				}
			}
			return next(ctx, method, req)
		}
	})
	for _, tool := range s.tools {
		mcp.AddTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest, args object) (*mcp.CallToolResult, object, error) {
			return nil, s.call(ctx, req.Params.Name, args), nil
		})
	}

	resources := map[string]func() object{
		"esp32p4://registry":     func() object { return s.registry(true) },
		"esp32p4://docs/sources": func() object { return object{"trm": trm(), "esp_idf_register_bases": idfSource()} },
		"esp32p4://media/blocks": func() object { return s.media(nil, true) },
		"esp32p4://trm/pie-hazards": func() object {
			return object{"data": object{"cycles_between_issues": "max(producer_def - consumer_use + 1, 0)", "citation": cite(232, 233)},
				"resource": object{"example": "Consecutive vector multiplications can contend for the same multipliers.", "citation": cite(233)},
				"control":  object{"taken_branch_redirect_cycles": 2, "citation": cite(234)}}
		},
	}
	for uri, read := range resources {
		server.AddResource(&mcp.Resource{URI: uri, Name: uri, MIMEType: "application/json"},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				b, err := json.Marshal(read())
				if err != nil {
					return nil, err
				}
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
					{URI: uri, MIMEType: "application/json", Text: string(b)},
				}}, nil
			})
	}
	return server
}

func main() {
	list := flag.Bool("list", false, "List MCP tools")
	paths := flag.Bool("paths", false, "Show configured PDF, timing capture and toolchain")
	registry := flag.Bool("registry", false, "Show knowledge coverage as JSON")
	showVersion := flag.Bool("version", false, "Show server version")
	flag.Parse()
	s, err := newService()
	if err == nil {
		switch {
		case *showVersion:
			fmt.Println("esp32p4-hw-mcp", version)
		case *list:
			names := []string{}
			for _, t := range s.tools {
				names = append(names, t.Name)
			}
			sort.Strings(names)
			fmt.Println(strings.Join(names, "\n"))
		case *registry:
			err = json.NewEncoder(os.Stdout).Encode(s.registry(true))
		case *paths:
			err = json.NewEncoder(os.Stdout).Encode(object{"data": "embedded", "pdf": os.Getenv("ESP32P4_TRM_PDF"), "corpus": os.Getenv("ESP32P4_TRM_CORPUS"),
				"timing_capture": os.Getenv("ESP32P4_TIMING_LOG"), "toolchain": binutilsStatus()})
		default:
			var after time.Duration
			after, err = idleAfter()
			if err == nil {
				idle := newIdleReclaimer(after, s.releaseIdleMemory)
				err = s.server(idle).Run(context.Background(), &mcp.StdioTransport{})
				idle.close()
			}
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
