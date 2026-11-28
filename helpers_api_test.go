package vibejson_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/thesyncim/vibejson"
	"github.com/thesyncim/vibejson/document"
)

func TestRawValueTrimSpace(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		want     string
		wantKind document.Kind
	}{
		{"empty", "", "", document.Invalid},
		{"only spaces", " \t\r\n  ", "", document.Invalid},
		{"already trimmed object", `{"a":1}`, `{"a":1}`, document.Object},
		{"padded object", "  \t\r\n{\"a\":1}\n\t  ", `{"a":1}`, document.Object},
		{"padded array", "\n[1, 2, 3] ", `[1, 2, 3]`, document.Array},
		{"padded string", `  "hello"  `, `"hello"`, document.String},
		{"padded number", "\t-12.34e+5\r\n", `-12.34e+5`, document.Number},
		{"padded true", " true ", "true", document.Bool},
		{"padded null", "\nnull\t", "null", document.Null},
		{"long leading spaces", strings.Repeat(" ", 24) + `{"k":"v"}` + "   ", `{"k":"v"}`, document.Object},
		{"non-json whitespace preserved", "\v{\"a\":1}\f", "\v{\"a\":1}\f", document.Invalid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := vibejson.RawValue{Src: []byte(tc.in)}.TrimSpace()
			if got := string(raw.Bytes()); got != tc.want {
				t.Fatalf("TrimSpace(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got := raw.Kind(); got != tc.wantKind {
				t.Fatalf("TrimSpace(%q).Kind() = %v, want %v", tc.in, got, tc.wantKind)
			}
		})
	}

	// Verify scalar accessors work after TrimSpace.
	if !(vibejson.RawValue{Src: []byte("  null  ")}).TrimSpace().IsNull() {
		t.Fatal("TrimSpace(null).IsNull() = false")
	}
	if b, ok := (vibejson.RawValue{Src: []byte("\ttrue\n")}).TrimSpace().Bool(); !ok || !b {
		t.Fatalf("TrimSpace(true).Bool() = (%v, %v), want (true, true)", b, ok)
	}
	if n, ok := (vibejson.RawValue{Src: []byte(" 42 ")}).TrimSpace().Int64(); !ok || n != 42 {
		t.Fatalf("TrimSpace(42).Int64() = (%d, %v), want (42, true)", n, ok)
	}
	if s, ok, err := (vibejson.RawValue{Src: []byte(` "hi" `)}).TrimSpace().Text(); err != nil || !ok || s != "hi" {
		t.Fatalf("TrimSpace(\"hi\").Text() = (%q, %v, %v), want (\"hi\", true, nil)", s, ok, err)
	}
}

func TestAppendStringMatchesEncodingJSON(t *testing.T) {
	inputs := []string{
		"",
		"a",
		"hello",
		"0123456789abcdef",
		"0123456789abcdef0123456789abcdef",
		strings.Repeat("clean_ascii_", 8),
		`quote " and slash \ and tabs` + "\t\n\r\b\f\x00\x1f",
		`<script>&"hello"</script>`,
		"café 😀 日本語",
		"line\u2028sep\u2029end",
		"bad\xffutf8\xfe",
		strings.Repeat("prefix_", 10) + `"escaped"` + strings.Repeat("_suffix", 10),
	}

	for _, s := range inputs {
		// AppendStringHTML must match encoding/json.Marshal exactly.
		wantHTML, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		gotHTML := vibejson.AppendStringHTML(nil, s)
		if !bytes.Equal(gotHTML, wantHTML) {
			t.Errorf("AppendStringHTML(%q) = %s, want %s", s, gotHTML, wantHTML)
		}

		// AppendString and AppendStringBytes must match encoding/json with SetEscapeHTML(false).
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(s); err != nil {
			t.Fatal(err)
		}
		wantNoHTML := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))

		got := vibejson.AppendString(nil, s)
		if !bytes.Equal(got, wantNoHTML) {
			t.Errorf("AppendString(%q) = %s, want %s", s, got, wantNoHTML)
		}
		gotBytes := vibejson.AppendStringBytes(nil, []byte(s))
		if !bytes.Equal(gotBytes, wantNoHTML) {
			t.Errorf("AppendStringBytes(%q) = %s, want %s", s, gotBytes, wantNoHTML)
		}

		// Prefix preservation.
		prefix := []byte("key:")
		withPrefix := vibejson.AppendString(append([]byte(nil), prefix...), s)
		if !bytes.HasPrefix(withPrefix, prefix) || !bytes.Equal(withPrefix[len(prefix):], wantNoHTML) {
			t.Errorf("AppendString with prefix(%q) = %s", s, withPrefix)
		}
	}
}

func TestValidNumber(t *testing.T) {
	valid := []string{
		"0",
		"-0",
		"1",
		"-1",
		"42",
		"9007199254740993",
		"123456789012345678901234567890",
		"0.0",
		"-0.125",
		"3.14159265358979323846",
		"1e0",
		"1E+10",
		"-1.23e-45",
		"0e0",
	}
	for _, s := range valid {
		if !vibejson.ValidNumber([]byte(s)) {
			t.Errorf("ValidNumber(%q) = false, want true", s)
		}
	}

	invalid := []string{
		"",
		" ",
		" 1",
		"1 ",
		"\t0\n",
		"+1",
		"-",
		"00",
		"01",
		"-01",
		".5",
		"1.",
		"1.e2",
		"1e",
		"1e+",
		"1e-",
		"1e2.3",
		"1x",
		"NaN",
		"Infinity",
		"-Infinity",
		"true",
		"null",
		`"1"`,
	}
	for _, s := range invalid {
		if vibejson.ValidNumber([]byte(s)) {
			t.Errorf("ValidNumber(%q) = true, want false", s)
		}
	}
}

func TestHelpersZeroAlloc(t *testing.T) {
	padded := vibejson.RawValue{Src: []byte("  {\"a\":1}  ")}
	if allocs := testing.AllocsPerRun(100, func() {
		if padded.TrimSpace().Kind() != document.Object {
			t.Fatal("unexpected kind")
		}
	}); allocs != 0 {
		t.Fatalf("RawValue.TrimSpace allocated %.1f times", allocs)
	}

	dst := make([]byte, 0, 256)
	sample := `hello "world" <tag> café`
	sampleBytes := []byte(sample)
	if allocs := testing.AllocsPerRun(100, func() {
		dst = vibejson.AppendString(dst[:0], sample)
		dst = vibejson.AppendStringHTML(dst[:0], sample)
		dst = vibejson.AppendStringBytes(dst[:0], sampleBytes)
	}); allocs != 0 {
		t.Fatalf("AppendString family allocated %.1f times", allocs)
	}

	num := []byte("-123456.789012345e+12")
	if allocs := testing.AllocsPerRun(100, func() {
		if !vibejson.ValidNumber(num) {
			t.Fatal("unexpected invalid number")
		}
	}); allocs != 0 {
		t.Fatalf("ValidNumber allocated %.1f times", allocs)
	}
}

func TestAppendStringExactCapacityZeroAlloc(t *testing.T) {
	cases := []struct {
		name string
		s    string
	}{
		{"quotes_and_slashes", `hello "world" \ path`},
		{"short_escaped_key", `a"b`},
		{"control_chars", "a\x00b\x01c\x1fd\te\nf\rg\bh\fi"},
		{"html_chars", `<script>&"hello"</script>`},
		{"utf8_and_line_sep", "café 😀 \u2028\u2029 \"end\""},
		{"clean_non_ascii_short", "café 😀"},
		{"invalid_utf8", "bad\xffutf8\"quote\"\xfe"},
		{"long_escaped_over_128", strings.Repeat("prefix_", 25) + `"quoted"` + "\x01<tag>&" + strings.Repeat("_suffix", 25)},
		{"long_dense_escaped_2kb", strings.Repeat("a\"b\\c\n<d>&", 200)},
		{"chunk_boundary_multibyte_utf8", "\"" + strings.Repeat("x", 126) + "😀" + strings.Repeat("y\"z", 300)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantNoHTML := vibejson.AppendString(nil, tc.s)
			wantHTML := vibejson.AppendStringHTML(nil, tc.s)

			// Verify exact-capacity pre-allocation produces 0 allocations and
			// byte-identical output for AppendString (NoHTML).
			bufNoHTML := make([]byte, 0, len(wantNoHTML))
			if allocs := testing.AllocsPerRun(100, func() {
				out := vibejson.AppendString(bufNoHTML[:0], tc.s)
				if !bytes.Equal(out, wantNoHTML) {
					t.Fatalf("AppendString exact-cap mismatch: got %s, want %s", out, wantNoHTML)
				}
			}); allocs != 0 {
				t.Fatalf("AppendString(cap=%d) allocated %.2f times, want 0", len(wantNoHTML), allocs)
			}

			// Same for AppendStringBytes.
			raw := []byte(tc.s)
			if allocs := testing.AllocsPerRun(100, func() {
				out := vibejson.AppendStringBytes(bufNoHTML[:0], raw)
				if !bytes.Equal(out, wantNoHTML) {
					t.Fatalf("AppendStringBytes exact-cap mismatch: got %s, want %s", out, wantNoHTML)
				}
			}); allocs != 0 {
				t.Fatalf("AppendStringBytes(cap=%d) allocated %.2f times, want 0", len(wantNoHTML), allocs)
			}

			// Same for AppendStringHTML.
			bufHTML := make([]byte, 0, len(wantHTML))
			if allocs := testing.AllocsPerRun(100, func() {
				out := vibejson.AppendStringHTML(bufHTML[:0], tc.s)
				if !bytes.Equal(out, wantHTML) {
					t.Fatalf("AppendStringHTML exact-cap mismatch: got %s, want %s", out, wantHTML)
				}
			}); allocs != 0 {
				t.Fatalf("AppendStringHTML(cap=%d) allocated %.2f times, want 0", len(wantHTML), allocs)
			}

			// Verify exact-capacity with non-empty prefix.
			const prefix = `{"key":`
			prefixedNoHTML := make([]byte, 0, len(prefix)+len(wantNoHTML))
			if allocs := testing.AllocsPerRun(100, func() {
				out := append(prefixedNoHTML[:0], prefix...)
				out = vibejson.AppendString(out, tc.s)
				if len(out) != len(prefix)+len(wantNoHTML) || !bytes.Equal(out[len(prefix):], wantNoHTML) {
					t.Fatalf("prefixed AppendString mismatch: got %s", out)
				}
			}); allocs != 0 {
				t.Fatalf("prefixed AppendString allocated %.2f times, want 0", allocs)
			}
		})
	}
}

func BenchmarkRawValueTrimSpace(b *testing.B) {
	trimmed := vibejson.RawValue{Src: []byte(`{"id":42,"name":"alice"}`)}
	padded := vibejson.RawValue{Src: []byte("   \n\t{\"id\":42,\"name\":\"alice\"}\t\n  ")}

	b.Run("Trimmed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if trimmed.TrimSpace().Kind() != document.Object {
				b.Fatal("bad kind")
			}
		}
	})
	b.Run("Padded", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if padded.TrimSpace().Kind() != document.Object {
				b.Fatal("bad kind")
			}
		}
	})
}

func BenchmarkAppendString(b *testing.B) {
	shortClean := "organization_id"
	longClean := strings.Repeat("abcdefgh", 16)
	escaped := `hello "world" \n line1` + "\n" + `line2 <tag>&more`
	dst := make([]byte, 0, 512)

	b.Run("ShortClean", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dst = vibejson.AppendString(dst[:0], shortClean)
		}
	})
	b.Run("LongClean128B", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dst = vibejson.AppendString(dst[:0], longClean)
		}
	})
	b.Run("Escaped", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dst = vibejson.AppendString(dst[:0], escaped)
		}
	})
	b.Run("EscapedHTML", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dst = vibejson.AppendStringHTML(dst[:0], escaped)
		}
	})
	exactEscapedCap := len(vibejson.AppendString(nil, escaped))
	exactEscapedBuf := make([]byte, 0, exactEscapedCap)
	b.Run("EscapedExactCap", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			exactEscapedBuf = vibejson.AppendString(exactEscapedBuf[:0], escaped)
		}
	})
	longEscaped := strings.Repeat(`hello "world" \n <tag>&`, 90)
	longEscapedCap := len(vibejson.AppendString(nil, longEscaped))
	longEscapedBuf := make([]byte, 0, longEscapedCap)
	b.Run("LongEscaped2KBExactCap", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			longEscapedBuf = vibejson.AppendString(longEscapedBuf[:0], longEscaped)
		}
	})
	pooledBuf := make([]byte, 0, 4096)
	b.Run("LongEscaped2KBPooled4KB", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			pooledBuf = vibejson.AppendString(pooledBuf[:0], longEscaped)
		}
	})
}

func BenchmarkValidNumberAPI(b *testing.B) {
	intNum := []byte("9007199254740993")
	floatNum := []byte("-123456.789012345678e+12")

	b.Run("Int64", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !vibejson.ValidNumber(intNum) {
				b.Fatal("invalid")
			}
		}
	})
	b.Run("FloatExp", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !vibejson.ValidNumber(floatNum) {
				b.Fatal("invalid")
			}
		}
	})
}
