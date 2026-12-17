package emitter

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"
)

// The same checks as regular expressions, which say more plainly what counts.
var (
	slowLocal = regexp.MustCompile(`\b_[A-Za-z]\w*\b`)
	slowField = regexp.MustCompile(`->\s*_[a-zA-Z]\w*`)
	slowDecl  = regexp.MustCompile(`\b(?:uint(?:8|16|32)|int|unsigned|bool|RecompReturn|CpuReturnScope|SrCompactCallSite|sr_compact_args_\w+)\s+\**\s*(_[A-Za-z]\w*)\b`)
)

func slowRegionBlockSafe(body string) bool {
	if !compactRegionExit.MatchString(body) || !slowCallsKnown(body) ||
		compactSpecial.MatchString(compactStatic.ReplaceAllString(body, "")) ||
		strings.Contains(body, "_return_origin") || strings.Contains(body, "_return_word_s") {
		return false
	}
	// The only owner locals in scope in the shared helper are the activation
	// inputs. Check the other generated locals have definitions in this block.
	code := compactLabel.ReplaceAllStringFunc(body, func(token string) string {
		if token[0] == '"' || token[0] == '/' {
			return " "
		}
		return token
	})
	if len(compactRegionAnyGo.FindAllString(code, -1)) != len(compactRegionGoto.FindAllString(code, -1)) {
		return false
	}
	locals := map[string]bool{"_entry_s": true, "_hrv": true}
	for _, decl := range slowDecl.FindAllStringSubmatch(code, -1) {
		locals[decl[1]] = true
	}
	for _, name := range slowLocal.FindAllString(slowField.ReplaceAllString(code, ""), -1) {
		if !locals[name] {
			return false
		}
	}
	return true
}

func slowCallsKnown(body string) bool {
	for _, match := range compactCallToken.FindAllStringSubmatch(body, -1) {
		name := match[1]
		switch name {
		case "if", "switch", "return", "WatchdogCheck", "RecompStackPop",
			"sr_return_native", "sr_tail_transfer", "sr_function_enter", "sr_entry_mx_check", "sr_missing_mx_variant_warn":
			continue
		}
		if strings.HasPrefix(name, "cpu_") || strings.HasPrefix(name, "sr_compact_") ||
			name == "sr_read_wram8" || name == "sr_read_wram16" || name == "sr_write_wram8" || name == "sr_write_wram16" {
			continue
		}
		return false
	}
	return true
}

func slowCanonicalBlock(body, owner string, labels map[string]string) string {
	body = compactLabel.ReplaceAllStringFunc(body, func(token string) string {
		if label := labels[token]; label != "" {
			return label
		}
		return token
	})
	names := make(map[string]string)
	body = compactTokens.ReplaceAllStringFunc(body, func(token string) string {
		switch token[0] {
		case '"':
			if token == owner {
				return "owner_name"
			}
			return token
		case '/':
			return ""
		default:
			if names[token] == "" {
				names[token] = fmt.Sprintf("_local%d", len(names))
			}
			return names[token]
		}
	})
	var normalized strings.Builder
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) != "" {
			normalized.WriteString(line)
			normalized.WriteByte('\n')
		}
	}
	return normalized.String()
}

// TestCanonicalRegionBlock compares the scanner with the expressions.
func TestCanonicalRegionBlock(t *testing.T) {
	pieces := []string{
		"    uint16 _v1 = _v22;\n", "  _tc1_2 = _t3 + _tc1_2;\n", "  _tc1 = _v; _tcx_1 = _v1a; a_v1 = 1;\n", "  goto L_8000_M0X0;\n", "  goto L_80AB_M1X0;  \t\n", "  xL_8000_M0X0 = L_8000_M0X01;\n",
		"  f(\"Owner\", \"L_8000_M0X0 _v1\");\n", "  /* _v1 */ x = 1; // _v2 L_8000_M0X0\n", "\n", "   \t \n", "  /* a\n b */\n", "  \"open _v1\n", "  /* open _v1\n", "  \"a\\\"b _v3\" + _v3;\n", "  _v1", " \t",
	}
	labels := map[string]string{"L_8000_M0X0": "L_shared_0", "L_80AB_M1X0": "L_shared_1"}
	random := rand.New(rand.NewSource(2))
	for n := range 100000 {
		var b strings.Builder
		for range 1 + random.Intn(8) {
			b.WriteString(pieces[random.Intn(len(pieces))])
		}
		body, use := b.String(), labels
		if n%3 == 0 {
			use = nil
		}
		if random.Intn(4) == 0 {
			at := random.Intn(len(body))
			body = body[:at] + body[min(len(body), at+random.Intn(4)):]
		}
		if got, want := canonicalCompactRegionBlock(body, `"Owner"`, use), slowCanonicalBlock(body, `"Owner"`, use); got != want {
			t.Fatalf("got %q, want %q for %q", got, want, body)
		}
	}
}

// TestRegionBlockSafe compares the scanner with the expressions on blocks put
// together from pieces that matter to either, whole and cut up.
func TestRegionBlockSafe(t *testing.T) {
	pieces := []string{
		"    cpu_trace_block(cpu, 0x018000);\n", "    WatchdogCheck();\n", "    uint16 _v1 = 0x12;\n", "    uint8 *_p = 0;\n", "    _v1 = cpu->A;\n", "    cpu->_flag_N = _v1;\n",
		"    x = cpu-> _flag_Z;\n", "    unsigned int _v2 = _entry_s;\n", "    sr_compact_op_12(cpu, _v2, _hrv);\n", "    { static const SrCompactCallSite _site = {1, 2};\n",
		"      other(cpu); }\n", "    static int _n;\n", "    /* _hidden static goto x */\n", "    // goto nowhere; _gone\n", "    f(\"_text \\\" static\");\n", "  # define X\n", "#if 1\n",
		"    if (cpu->_flag_C == 1) { goto L_8000_M0X0; }\n", "    goto L_8012_M1X0;\n", "    goto  L_8012_M1X0;\n", "    return sr_return_native(cpu, _entry_s);\n", "    { return _r; }\n",
		"    RecompReturn _r = cpu_x(cpu);\n", "    goto L_8012_M1X0; /* fall-through */\n", "\n", "   \n", "    __LINE__;\n", "    a = __b; 0x_c; 12_d;\n", "    sr_compact_args_ab _args = 1;\n",
		"    sr_compact_args_ _bare;\n", "    \"open\n", "    /* open\n", "    _return_origin;\n", "    bool*_q;\n", "    int\n*\n_w;\n", "    sr_read_wram8(_w);\n", "    9call(1); (2);\n",
	}
	random := rand.New(rand.NewSource(1))
	safe := 0
	for range 200000 {
		var b strings.Builder
		for range 1 + random.Intn(7) {
			b.WriteString(pieces[random.Intn(len(pieces))])
		}
		if random.Intn(2) == 0 {
			b.WriteString(pieces[17+random.Intn(7)])
		}
		body := b.String()
		if random.Intn(4) == 0 {
			at := random.Intn(len(body))
			body = body[:at] + body[min(len(body), at+random.Intn(4)):]
		}
		want := slowRegionBlockSafe(body)
		if got := compactRegionBlockSafe(body); got != want {
			t.Fatalf("got %v, want %v for\n%s", got, want, body)
		}
		if got, want := compactFunctionCallsKnown(body), slowCallsKnown(body); got != want {
			t.Fatalf("calls: got %v, want %v for\n%s", got, want, body)
		}
		if want {
			safe++
		}
	}
	if safe < 1000 {
		t.Errorf("only %d blocks were safe", safe)
	}
}
