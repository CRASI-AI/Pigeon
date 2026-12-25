package protocol

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const maxJSONDepth = 64

// ParseStrictJSON parses exactly one JSON value and rejects duplicate object
// keys at every depth. It returns the generic value produced with json.Number
// so number spellings survive until canonicalization.
func ParseStrictJSON(data []byte) (any, *Error) {
	if len(data) == 0 {
		return nil, E(CodeInvalidJSON, "empty JSON")
	}
	if !utf8.Valid(data) {
		return nil, E(CodeInvalidJSON, "JSON is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseStrictValue(dec, 0, "$")
	if err != nil {
		return nil, err
	}
	if tok, err := dec.Token(); err != io.EOF {
		if err == nil {
			_ = tok
			return nil, E(CodeInvalidJSON, "JSON has trailing data")
		}
		return nil, E(CodeInvalidJSON, "JSON has trailing data")
	}
	return v, nil
}

func parseStrictValue(dec *json.Decoder, depth int, path string) (any, *Error) {
	if depth > maxJSONDepth {
		return nil, E(CodeInvalidJSON, "JSON nesting is too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, E(CodeInvalidJSON, "unexpected end of JSON")
		}
		return nil, E(CodeInvalidJSON, "invalid JSON")
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			m := make(map[string]any)
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, E(CodeInvalidJSON, "invalid JSON object")
				}
				key, ok := kt.(string)
				if !ok {
					return nil, E(CodeInvalidJSON, "object key is not a string")
				}
				if _, exists := m[key]; exists {
					return nil, E(CodeDuplicateKey, "duplicate JSON key at "+path)
				}
				childPath := path + "." + key
				v, e := parseStrictValue(dec, depth+1, childPath)
				if e != nil {
					return nil, e
				}
				m[key] = v
			}
			end, err := dec.Token()
			if err != nil {
				return nil, E(CodeInvalidJSON, "unterminated JSON object")
			}
			if d, ok := end.(json.Delim); !ok || d != '}' {
				return nil, E(CodeInvalidJSON, "unterminated JSON object")
			}
			return m, nil
		case '[':
			arr := make([]any, 0)
			i := 0
			for dec.More() {
				v, e := parseStrictValue(dec, depth+1, fmt.Sprintf("%s[%d]", path, i))
				if e != nil {
					return nil, e
				}
				arr = append(arr, v)
				i++
			}
			end, err := dec.Token()
			if err != nil {
				return nil, E(CodeInvalidJSON, "unterminated JSON array")
			}
			if d, ok := end.(json.Delim); !ok || d != ']' {
				return nil, E(CodeInvalidJSON, "unterminated JSON array")
			}
			return arr, nil
		default:
			return nil, E(CodeInvalidJSON, "invalid JSON delimiter")
		}
	case nil, bool, string, json.Number:
		return t, nil
	default:
		return nil, E(CodeInvalidJSON, "invalid JSON value")
	}
}

// StrictDecode validates duplicate keys and JSON shape, then unmarshals into a
// typed struct with unknown fields rejected.
func StrictDecode(data []byte, dst any) *Error {
	if _, e := ParseStrictJSON(data); e != nil {
		return e
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return E(CodeInvalidArgument, "invalid request shape: "+err.Error())
	}
	if err := ensureEOF(dec); err != nil {
		return err
	}
	return nil
}

func ensureEOF(dec *json.Decoder) *Error {
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return E(CodeInvalidJSON, "JSON has trailing data")
		}
		return E(CodeInvalidJSON, "JSON has trailing data")
	}
	return nil
}

// CheckStrict validates only JSON syntax and duplicate keys.
func CheckStrict(data []byte) *Error {
	_, e := ParseStrictJSON(data)
	return e
}

// CanonicalJSON validates data as strict JSON and returns RFC 8785 JCS bytes
// for the subset used by Pigeon: null, bool, number, string, array, object.
func CanonicalJSON(data []byte) ([]byte, *Error) {
	v, e := ParseStrictJSON(data)
	if e != nil {
		return nil, e
	}
	return CanonicalValue(v)
}

// CanonicalValue canonicalizes a value already produced by ParseStrictJSON
// (or its integer/float64 equivalents).
func CanonicalValue(v any) ([]byte, *Error) {
	var buf bytes.Buffer
	if e := writeJCS(&buf, v, 0); e != nil {
		return nil, e
	}
	return buf.Bytes(), nil
}

func writeJCS(buf *bytes.Buffer, v any, depth int) *Error {
	if depth > maxJSONDepth {
		return E(CodeInvalidJSON, "JSON nesting is too deep")
	}
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		writeJCSString(buf, x)
	case json.Number:
		s, e := formatJCSNumber(x.String())
		if e != nil {
			return e
		}
		buf.WriteString(s)
	case float64:
		s, e := formatJCSNumber(strconv.FormatFloat(x, 'g', -1, 64))
		if e != nil {
			return e
		}
		buf.WriteString(s)
	case float32:
		s, e := formatJCSNumber(strconv.FormatFloat(float64(x), 'g', -1, 32))
		if e != nil {
			return e
		}
		buf.WriteString(s)
	case int:
		buf.WriteString(strconv.Itoa(x))
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
	case int32:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if e := writeJCS(buf, item, depth+1); e != nil {
				return e
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return lessUTF16(keys[i], keys[j]) })
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJCSString(buf, k)
			buf.WriteByte(':')
			if e := writeJCS(buf, x[k], depth+1); e != nil {
				return e
			}
		}
		buf.WriteByte('}')
	default:
		return E(CodeInvalidJSON, fmt.Sprintf("unsupported JSON value type %T", v))
	}
	return nil
}

func lessUTF16(a, b string) bool {
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	n := len(ua)
	if len(ub) < n {
		n = len(ub)
	}
	for i := 0; i < n; i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func writeJCSString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else if r == utf8.RuneError {
				// A literal invalid UTF-8 byte cannot exist in parsed JSON;
				// keep a valid replacement encoding deterministic.
				buf.WriteRune(utf8.RuneError)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

// formatJCSNumber implements the ECMAScript Number-to-String representation
// required by RFC 8785, including the fixed/exponential switch points at 1e21
// and 1e-6.
func formatJCSNumber(in string) (string, *Error) {
	if in == "" {
		return "", E(CodeInvalidJSON, "empty number")
	}
	f, err := strconv.ParseFloat(in, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return "", E(CodeInvalidJSON, "number is not a finite IEEE-754 value")
	}
	if f == 0 { // also maps -0 to 0
		return "0", nil
	}
	neg := math.Signbit(f)
	abs := math.Abs(f)
	repr := strconv.FormatFloat(abs, 'e', -1, 64)
	parts := strings.Split(repr, "e")
	if len(parts) != 2 {
		return "", E(CodeInvalidJSON, "unsupported number spelling")
	}
	mant := parts[0]
	exp, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", E(CodeInvalidJSON, "unsupported number exponent")
	}
	digits := strings.Replace(mant, ".", "", 1)
	digits = strings.TrimRight(digits, "0")
	if digits == "" {
		return "0", nil
	}
	// Let n be the position of the decimal point relative to the first digit:
	// value = 0.digits * 10^n.
	n := exp + 1
	var out string
	switch {
	case n >= 1 && n <= 21:
		if n >= len(digits) {
			out = digits + strings.Repeat("0", n-len(digits))
		} else {
			out = digits[:n] + "." + digits[n:]
		}
	case n <= 0 && n > -6:
		out = "0." + strings.Repeat("0", -n) + digits
	default:
		if len(digits) == 1 {
			out = digits
		} else {
			out = digits[:1] + "." + digits[1:]
		}
		e := n - 1
		if e >= 0 {
			out += "e+" + strconv.Itoa(e)
		} else {
			out += "e-" + strconv.Itoa(-e)
		}
	}
	if neg {
		out = "-" + out
	}
	return out, nil
}

// SHA256Hex returns a lowercase hex digest.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// RequestHash covers the primitive name, protocol version, and complete
// arguments. Transport ids and credentials are deliberately not arguments.
func RequestHash(tool string, args any) (string, *Error) {
	wrap := map[string]any{
		"tool":      tool,
		"arguments": args,
	}
	raw, err := json.Marshal(wrap)
	if err != nil {
		return "", E(CodeInvalidJSON, "request cannot be canonicalized")
	}
	canon, e := CanonicalJSON(raw)
	if e != nil {
		return "", e
	}
	return SHA256Hex(canon), nil
}

// NewID returns a random, non-reusable identifier with the given prefix.
func NewID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}
