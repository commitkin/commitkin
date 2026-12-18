package main

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// Use strict JSON syntax (including unique keys) before decoding with UseNumber.
// Limit nesting, token count and numeric work independently of the byte limit.
func boundedJSON(data []byte, suite bool) bool {
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for count := 0; ; count++ {
		tok, err := d.ReadToken()
		if err != nil || count >= 50000 || d.StackDepth() > 64 || tok.Kind() == '0' && len(tok.String()) > 1024 {
			return false
		}
		// A null option (especially concurrent) would silently decode as absent.
		if suite && d.StackDepth() == 2 && tok.Kind() == 'n' && d.StackPointer().LastToken() != "body" {
			return false
		}
		if d.StackDepth() == 0 {
			break
		}
	}
	return len(bytes.Trim(data[d.InputOffset():], " \t\r\n")) == 0
}

func parseDocument(data []byte) (any, bool) {
	if !boundedJSON(data, false) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var v any
	err := decoder.Decode(&v)
	return v, err == nil
}

// Compare significant digits and a decimal exponent. Never expand 1e999999
// into an integer or round a database ID through float64.
func decimal(n json.Number) string {
	s, e, _ := strings.Cut(strings.ToLower(n.String()), "e")
	whole, fraction, _ := strings.Cut(s, ".")
	digits := strings.TrimLeft(strings.TrimPrefix(whole, "-")+fraction, "0")
	if digits == "" {
		return "0"
	}
	significant := strings.TrimRight(digits, "0")
	var exponent big.Int
	if e != "" {
		exponent.SetString(e, 10)
	}
	exponent.Add(&exponent, big.NewInt(int64(len(digits)-len(significant)-len(fraction))))
	if whole[0] == '-' {
		significant = "-" + significant
	}
	return significant + "e" + exponent.String()
}

func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number:
		return "number"
	case []any:
		return "array"
	default:
		return "object"
	}
}

// Mask only a present, non-null scalar. Presence and type remain observable.
func excludeScalar(v any, p jsontext.Pointer) bool {
	for key := range p.Parent().Tokens() {
		switch obj := v.(type) {
		case map[string]any:
			v = obj[key]
		case []any:
			i, ok := arrayIndex(obj, key)
			if !ok {
				return false
			}
			v = obj[i]
		default:
			return false
		}
	}
	key := p.LastToken()
	switch obj := v.(type) {
	case map[string]any:
		if mask, ok := maskValue(obj[key]); ok {
			obj[key] = mask
			return true
		}
	case []any:
		if i, ok := arrayIndex(obj, key); ok {
			if mask, ok := maskValue(obj[i]); ok {
				obj[i] = mask
				return true
			}
		}
	}
	return false
}

func arrayIndex(a []any, key string) (int, bool) {
	i, err := strconv.Atoi(key)
	return i, err == nil && i >= 0 && i < len(a) && strconv.Itoa(i) == key
}

func maskValue(v any) (any, bool) {
	switch v.(type) {
	case string:
		return "", true
	case bool:
		return false, true
	case json.Number:
		return json.Number("0"), true
	}
	return nil, false
}

type differences struct {
	Count   int      `json:"difference_count"`
	Details []string `json:"details,omitempty"`
}

func (d *differences) add(detail string) {
	d.Count++
	if len(d.Details) < 12 {
		d.Details = append(d.Details, detail)
	}
}

func (d *differences) document(path string, a, b any, show []string) {
	if jsonKind(a) != jsonKind(b) {
		d.add(path + ": " + jsonKind(a) + " -> " + jsonKind(b))
		return
	}
	switch x := a.(type) {
	case map[string]any:
		y := b.(map[string]any)
		keys := slices.AppendSeq(slices.Collect(maps.Keys(x)), maps.Keys(y))
		slices.Sort(keys)
		for i, key := range slices.Compact(keys) {
			label := key
			if !slices.Contains(show, key) {
				label = "@" + strconv.Itoa(i)
			}
			child := path + "/" + label
			left, lok := x[key]
			right, rok := y[key]
			switch {
			case !lok:
				d.add(child + ": added " + jsonKind(right))
			case !rok:
				d.add(child + ": missing " + jsonKind(left))
			default:
				d.document(child, left, right, show)
			}
		}
	case []any:
		y := b.([]any)
		if len(x) != len(y) {
			d.add(fmt.Sprintf("%s: array length %d -> %d", path, len(x), len(y)))
		}
		for i := range min(len(x), len(y)) {
			d.document(path+"/"+strconv.Itoa(i), x[i], y[i], show)
		}
	case json.Number:
		if decimal(x) != decimal(b.(json.Number)) {
			d.add(path + ": number changed")
		}
	default:
		if a != b {
			d.add(path + ": " + jsonKind(a) + " changed")
		}
	}
}
