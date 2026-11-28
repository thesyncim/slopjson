package vibejson

import (
	"encoding/binary"
	"math/bits"
	"slices"
	"unicode/utf8"

	"github.com/thesyncim/vibejson/x/byteview"
	"github.com/thesyncim/vibejson/x/scanner"
)

const encodeHexDigits = "0123456789abcdef"

// jsonEscapeWordNoHTML and jsonEscapeWordHTML pack the complete JSON output
// for every ASCII byte (< 128) into a single uint64:
//   - bits 0..47:  little-endian output bytes (1 byte verbatim for clean ASCII,
//     2 bytes for \", \\, \b, \f, \n, \r, \t, or 6 bytes for \u00xx)
//   - bits 56..63: output byte length (1, 2, or 6)
//
// Storing clean ASCII bytes as length-1 entries makes SWAR bitmask draining
// exact even when a control byte (< 0x20) propagates a borrow into a following
// space byte (0x20) in stringSpecialMask / htmlStringSpecialMask.
var jsonEscapeWordNoHTML = func() (t [128]uint64) {
	const u00Base = uint64('\\') | uint64('u')<<8 | uint64('0')<<16 | uint64('0')<<24 | uint64(6)<<56
	for c := 0; c < 0x20; c++ {
		t[c] = u00Base | uint64(encodeHexDigits[c>>4])<<32 | uint64(encodeHexDigits[c&0xF])<<40
	}
	for c := 0x20; c < 128; c++ {
		t[c] = uint64(c) | uint64(1)<<56
	}
	t['"'] = uint64('\\') | uint64('"')<<8 | uint64(2)<<56
	t['\\'] = uint64('\\') | uint64('\\')<<8 | uint64(2)<<56
	t['\b'] = uint64('\\') | uint64('b')<<8 | uint64(2)<<56
	t['\f'] = uint64('\\') | uint64('f')<<8 | uint64(2)<<56
	t['\n'] = uint64('\\') | uint64('n')<<8 | uint64(2)<<56
	t['\r'] = uint64('\\') | uint64('r')<<8 | uint64(2)<<56
	t['\t'] = uint64('\\') | uint64('t')<<8 | uint64(2)<<56
	return t
}()

var jsonEscapeWordHTML = func() (t [128]uint64) {
	const u00Base = uint64('\\') | uint64('u')<<8 | uint64('0')<<16 | uint64('0')<<24 | uint64(6)<<56
	t = jsonEscapeWordNoHTML
	for _, c := range []byte{'<', '>', '&'} {
		t[c] = u00Base | uint64(encodeHexDigits[c>>4])<<32 | uint64(encodeHexDigits[c&0xF])<<40
	}
	return t
}()

const u202PrefixLE = uint32('\\') | uint32('u')<<8 | uint32('2')<<16 | uint32('0')<<24

// appendShortCleanJSONBytes quotes short byte spans when no byte needs
// escaping, testing and copying word-at-a-time instead of byte-at-a-time or
// paying SIMD vector setup. The caller must guarantee 1 <= len(src) <= 32.
// ok reports whether it emitted; any flagged byte, or a dst without room for
// the quoted string, defers to the general path.
func appendShortCleanJSONBytes(dst, src []byte, escapeHTML bool) ([]byte, bool) {
	n := uint(len(src))
	if cap(dst)-len(dst) < int(n)+2 {
		return dst, false
	}
	if n > 16 {
		w0 := binary.LittleEndian.Uint64(src[0:8])
		w1 := binary.LittleEndian.Uint64(src[8:16])
		w2 := binary.LittleEndian.Uint64(src[n-16 : n-8])
		w3 := binary.LittleEndian.Uint64(src[n-8 : n])
		var mask uint64
		if escapeHTML {
			mask = scanner.HTMLStringSpecialMask64(w0) |
				scanner.HTMLStringSpecialMask64(w1) |
				scanner.HTMLStringSpecialMask64(w2) |
				scanner.HTMLStringSpecialMask64(w3)
		} else {
			mask = scanner.StringSpecialMask64(w0) |
				scanner.StringSpecialMask64(w1) |
				scanner.StringSpecialMask64(w2) |
				scanner.StringSpecialMask64(w3)
		}
		if mask != 0 {
			return dst, false
		}
		start := len(dst)
		dst = dst[:start+int(n)+2]
		out := dst[start : start+int(n)+2]
		out[0] = '"'
		binary.LittleEndian.PutUint64(out[1:9], w0)
		binary.LittleEndian.PutUint64(out[9:17], w1)
		binary.LittleEndian.PutUint64(out[int(n)-15:int(n)-7], w2)
		binary.LittleEndian.PutUint64(out[int(n)-7:int(n)+1], w3)
		out[int(n)+1] = '"'
		return dst, true
	}
	if n >= 8 {
		w0 := binary.LittleEndian.Uint64(src[:8])
		w1 := binary.LittleEndian.Uint64(src[n-8 : n])
		var mask uint64
		if escapeHTML {
			mask = scanner.HTMLStringSpecialMask64(w0) | scanner.HTMLStringSpecialMask64(w1)
		} else {
			mask = scanner.StringSpecialMask64(w0) | scanner.StringSpecialMask64(w1)
		}
		if mask != 0 {
			return dst, false
		}
		start := len(dst)
		dst = dst[:start+int(n)+2]
		out := dst[start : start+int(n)+2]
		out[0] = '"'
		binary.LittleEndian.PutUint64(out[1:9], w0)
		binary.LittleEndian.PutUint64(out[int(n)-7:int(n)+1], w1)
		out[int(n)+1] = '"'
		return dst, true
	}
	// Overlapped halves build the exact zero-padded word image of src for one
	// mask probe; padding lanes are discarded from the mask.
	var w uint64
	switch {
	case n >= 4:
		w = uint64(binary.LittleEndian.Uint32(src[:4])) | uint64(binary.LittleEndian.Uint32(src[n-4:n]))<<((n-4)*8)
	case n >= 2:
		w = uint64(binary.LittleEndian.Uint16(src[:2])) | uint64(binary.LittleEndian.Uint16(src[n-2:n]))<<((n-2)*8)
	default:
		w = uint64(src[0])
	}
	var mask uint64
	if escapeHTML {
		mask = scanner.HTMLStringSpecialMask64(w)
	} else {
		mask = scanner.StringSpecialMask64(w)
	}
	if mask&(uint64(1)<<(8*n)-1) != 0 {
		return dst, false
	}
	start := len(dst)
	dst = dst[:start+int(n)+2]
	out := dst[start : start+int(n)+2]
	// Include the opening quote in the word so every store stays within the
	// result, even when the caller exposes more unused destination capacity.
	w = w<<8 | '"'
	switch {
	case n >= 6:
		binary.LittleEndian.PutUint64(out[:8], w)
	case n >= 2:
		binary.LittleEndian.PutUint32(out[:4], uint32(w))
		binary.LittleEndian.PutUint32(out[n-2:n+2], uint32(w>>((n-2)*8)))
	default:
		binary.LittleEndian.PutUint16(out[:2], uint16(w))
	}
	out[int(n)+1] = '"'
	return dst, true
}

// Provenance: GO-STRING-001.
// The scalar escape behavior and control-flow shape are conservatively treated
// as adapted from Go commit d468ad3648be469ffc4090e4586c29709182d6b6,
// src/encoding/json/encode.go appendString; BSD-3-Clause, see LICENSE-GO.
// SIMD prefix scanning, fused copies, and buffer integration are local changes.
//
// AppendString appends s as a quoted JSON string to dst, escaping quotes,
// backslashes, ASCII control bytes (< 0x20), U+2028, and U+2029, and replacing
// invalid UTF-8 with U+FFFD. HTML characters ('<', '>', '&') are preserved
// verbatim; use [AppendStringHTML] for encoding/json's HTML-escaped form.
//
// The returned slice is caller-owned and reuses dst's capacity when sufficient.
func AppendString(dst []byte, s string) []byte {
	return appendEncodedJSONString(dst, s, false)
}

// AppendStringHTML appends s as a quoted JSON string to dst with the same
// escaping as [Marshal] and encoding/json (including '<', '>', and '&' as
// \u003c, \u003e, and \u0026).
//
// The returned slice is caller-owned and reuses dst's capacity when sufficient.
func AppendStringHTML(dst []byte, s string) []byte {
	return appendEncodedJSONString(dst, s, true)
}

// AppendStringBytes appends src as a quoted JSON string to dst without
// converting src to a Go string, using the same escaping rules as
// [AppendString]. The writable capacity of dst must not overlap src.
func AppendStringBytes(dst, src []byte) []byte {
	return appendEncodedJSONBytes(dst, src, false)
}

// appendEncodedJSONString appends s as a quoted JSON string with
// encoding/json's spelling: control bytes, quotes, and backslashes are
// escaped, invalid UTF-8 uses the active encoding/json release's spelling,
// U+2028/U+2029 are escaped, and
// escapeHTML additionally escapes '<', '>', and '&'.
func appendEncodedJSONString(dst []byte, s string, escapeHTML bool) []byte {
	return appendEncodedJSONBytes(dst, byteview.Bytes(s), escapeHTML)
}

// appendEncodedJSONBytes appends src as a quoted JSON string without
// converting src to a Go string.
func appendEncodedJSONBytes(dst, src []byte, escapeHTML bool) []byte {
	const shortCleanMaxBytes = 32
	const fusedCopyMinBytes = 16

	n := len(src)
	if n <= shortCleanMaxBytes {
		if n == 0 {
			return append(dst, '"', '"')
		}
		// Inline the common 8..16 byte clean string fast path directly here to
		// avoid a second function call on typical JSON keys and identifiers.
		if n >= 8 && n <= 16 && cap(dst)-len(dst) >= n+2 {
			w0 := binary.LittleEndian.Uint64(src[:8])
			w1 := binary.LittleEndian.Uint64(src[n-8 : n])
			var mask uint64
			if escapeHTML {
				mask = scanner.HTMLStringSpecialMask64(w0) | scanner.HTMLStringSpecialMask64(w1)
			} else {
				mask = scanner.StringSpecialMask64(w0) | scanner.StringSpecialMask64(w1)
			}
			if mask == 0 {
				start := len(dst)
				dst = dst[:start+n+2]
				out := dst[start : start+n+2]
				out[0] = '"'
				binary.LittleEndian.PutUint64(out[1:9], w0)
				binary.LittleEndian.PutUint64(out[n-7:n+1], w1)
				out[n+1] = '"'
				return dst
			}
		} else if out, ok := appendShortCleanJSONBytes(dst, src, escapeHTML); ok {
			return out
		}
	}
	if n >= fusedCopyMinBytes {
		if cap(dst)-len(dst) < n+2 {
			dst = slices.Grow(dst, n+2)
		}
		start := len(dst)
		dst = dst[:start+n+2]
		dst[start] = '"'
		var first int
		if escapeHTML {
			first = scanner.CopyHTMLStringPrefix(dst[start+1:start+1+n], src)
		} else {
			first = scanner.CopyStringPrefix(dst[start+1:start+1+n], src)
		}
		if first == n {
			dst[start+1+n] = '"'
			return dst
		}
		if first >= 0 {
			dst = dst[:start+1+first]
			if escapeHTML {
				return appendEncodedJSONBytesTailHTML(dst, src, first, true)
			}
			return appendEncodedJSONBytesTailNoHTML(dst, src, first, true)
		}
		dst = dst[:start+1]
		if escapeHTML {
			return appendEncodedJSONBytesTailHTML(dst, src, 0, false)
		}
		return appendEncodedJSONBytesTailNoHTML(dst, src, 0, false)
	}
	dst = append(dst, '"')
	if escapeHTML {
		return appendEncodedJSONBytesTailHTML(dst, src, 0, false)
	}
	return appendEncodedJSONBytesTailNoHTML(dst, src, 0, false)
}

//go:noinline
func appendEncodedJSONBytesTailNoHTML(dst, src []byte, first int, copiedPrefix bool) []byte {
	if !copiedPrefix {
		first = scanStringSpecial(src, 0)
	}
	n := len(src)
	if first == n {
		dst = append(dst, src...)
		return append(dst, '"')
	}
	if !copiedPrefix && first > 0 {
		dst = append(dst, src[:first]...)
	}
	if src[first] >= 0x80 && n-first >= 32 && validUTF8NoLineSeparatorFast(src[first:]) {
		return appendEncodedJSONBytesCleanUTF8(dst, src, first, false)
	}
	i := first
	for i < n {
		chunkEnd := n
		rem := n - i
		chunkRem := rem
		if chunkRem > 128 {
			chunkEnd = i + 128
			chunkRem = 128
		}
		if avail := cap(dst) - len(dst); avail < chunkRem*6+8 {
			if avail >= rem+1 {
				return appendEncodedJSONBytesExact(dst, src, i, false)
			}
			dst = slices.Grow(dst, chunkRem*6+16)
		}
		pos := len(dst)
		out := dst[:cap(dst)]
		s := src[:chunkEnd]
		// While at least 16 input bytes remain in this chunk, at least 8 input
		// bytes plus the closing quote follow the current 8-byte word, so
		// speculative 8-byte stores never write past the final result length.
		for i+16 <= len(s) {
			w := binary.LittleEndian.Uint64(s[i : i+8])
			m := scanner.StringSpecialMask64(w)
			if m == 0 {
				binary.LittleEndian.PutUint64(out[pos:], w)
				pos += 8
				i += 8
				continue
			}
			prev := 0
			for m != 0 {
				lane := bits.TrailingZeros64(m) >> 3
				m &= m - 1
				binary.LittleEndian.PutUint64(out[pos:], w>>(uint(prev)*8))
				pos += lane - prev
				c := byte(w >> (uint(lane) * 8))
				if c < 0x80 {
					ew := jsonEscapeWordNoHTML[c]
					binary.LittleEndian.PutUint64(out[pos:], ew)
					pos += int(ew >> 56)
					prev = lane + 1
				} else {
					// Non-ASCII byte: hand off to rune decoder at i+lane.
					i += lane
					r, size := utf8.DecodeRune(src[i:])
					if r == utf8.RuneError && size == 1 {
						out[pos] = 0xEF
						out[pos+1] = 0xBF
						out[pos+2] = 0xBD
						pos += 3
						i++
					} else if r == '\u2028' || r == '\u2029' {
						binary.LittleEndian.PutUint32(out[pos:], u202PrefixLE)
						out[pos+4] = '2'
						out[pos+5] = encodeHexDigits[r&0xF]
						pos += 6
						i += size
					} else {
						out[pos] = src[i]
						out[pos+1] = src[i+1]
						if size >= 3 {
							out[pos+2] = src[i+2]
							if size == 4 {
								out[pos+3] = src[i+3]
							}
						}
						pos += size
						i += size
					}
					goto nextWordNoHTML
				}
			}
			if prev < 8 {
				binary.LittleEndian.PutUint64(out[pos:], w>>(uint(prev)*8))
				pos += 8 - prev
			}
			i += 8
		nextWordNoHTML:
		}
		if i+8 <= len(s) {
			w := binary.LittleEndian.Uint64(s[i : i+8])
			if scanner.StringSpecialMask64(w) == 0 {
				binary.LittleEndian.PutUint64(out[pos:], w)
				pos += 8
				i += 8
			}
		}
		for i < chunkEnd {
			c := src[i]
			if c < 0x80 {
				ew := jsonEscapeWordNoHTML[c]
				switch ew >> 56 {
				case 1:
					out[pos] = c
					pos++
				case 2:
					binary.LittleEndian.PutUint16(out[pos:], uint16(ew))
					pos += 2
				default:
					binary.LittleEndian.PutUint32(out[pos:], uint32(ew))
					binary.LittleEndian.PutUint16(out[pos+4:], uint16(ew>>32))
					pos += 6
				}
				i++
			} else {
				r, size := utf8.DecodeRune(src[i:])
				if r == utf8.RuneError && size == 1 {
					out[pos] = 0xEF
					out[pos+1] = 0xBF
					out[pos+2] = 0xBD
					pos += 3
					i++
				} else if r == '\u2028' || r == '\u2029' {
					binary.LittleEndian.PutUint32(out[pos:], u202PrefixLE)
					out[pos+4] = '2'
					out[pos+5] = encodeHexDigits[r&0xF]
					pos += 6
					i += size
				} else {
					out[pos] = src[i]
					out[pos+1] = src[i+1]
					if size >= 3 {
						out[pos+2] = src[i+2]
						if size == 4 {
							out[pos+3] = src[i+3]
						}
					}
					pos += size
					i += size
				}
			}
		}
		if i >= n {
			out[pos] = '"'
			return out[:pos+1]
		}
		dst = out[:pos]
	}
	return append(dst, '"')
}

//go:noinline
func appendEncodedJSONBytesTailHTML(dst, src []byte, first int, copiedPrefix bool) []byte {
	if !copiedPrefix {
		first = scanEncodedHTMLSpecialFast(src, 0)
	}
	n := len(src)
	if first == n {
		dst = append(dst, src...)
		return append(dst, '"')
	}
	if !copiedPrefix && first > 0 {
		dst = append(dst, src[:first]...)
	}
	if src[first] >= 0x80 && n-first >= 32 && validUTF8NoLineSeparatorFast(src[first:]) {
		return appendEncodedJSONBytesCleanUTF8(dst, src, first, true)
	}
	i := first
	for i < n {
		chunkEnd := n
		rem := n - i
		chunkRem := rem
		if chunkRem > 128 {
			chunkEnd = i + 128
			chunkRem = 128
		}
		if avail := cap(dst) - len(dst); avail < chunkRem*6+8 {
			if avail >= rem+1 {
				return appendEncodedJSONBytesExact(dst, src, i, true)
			}
			dst = slices.Grow(dst, chunkRem*6+16)
		}
		pos := len(dst)
		out := dst[:cap(dst)]
		s := src[:chunkEnd]
		for i+16 <= len(s) {
			w := binary.LittleEndian.Uint64(s[i : i+8])
			m := scanner.HTMLStringSpecialMask64(w)
			if m == 0 {
				binary.LittleEndian.PutUint64(out[pos:], w)
				pos += 8
				i += 8
				continue
			}
			prev := 0
			for m != 0 {
				lane := bits.TrailingZeros64(m) >> 3
				m &= m - 1
				binary.LittleEndian.PutUint64(out[pos:], w>>(uint(prev)*8))
				pos += lane - prev
				c := byte(w >> (uint(lane) * 8))
				if c < 0x80 {
					ew := jsonEscapeWordHTML[c]
					binary.LittleEndian.PutUint64(out[pos:], ew)
					pos += int(ew >> 56)
					prev = lane + 1
				} else {
					i += lane
					r, size := utf8.DecodeRune(src[i:])
					if r == utf8.RuneError && size == 1 {
						out[pos] = 0xEF
						out[pos+1] = 0xBF
						out[pos+2] = 0xBD
						pos += 3
						i++
					} else if r == '\u2028' || r == '\u2029' {
						binary.LittleEndian.PutUint32(out[pos:], u202PrefixLE)
						out[pos+4] = '2'
						out[pos+5] = encodeHexDigits[r&0xF]
						pos += 6
						i += size
					} else {
						out[pos] = src[i]
						out[pos+1] = src[i+1]
						if size >= 3 {
							out[pos+2] = src[i+2]
							if size == 4 {
								out[pos+3] = src[i+3]
							}
						}
						pos += size
						i += size
					}
					goto nextWordHTML
				}
			}
			if prev < 8 {
				binary.LittleEndian.PutUint64(out[pos:], w>>(uint(prev)*8))
				pos += 8 - prev
			}
			i += 8
		nextWordHTML:
		}
		if i+8 <= len(s) {
			w := binary.LittleEndian.Uint64(s[i : i+8])
			if scanner.HTMLStringSpecialMask64(w) == 0 {
				binary.LittleEndian.PutUint64(out[pos:], w)
				pos += 8
				i += 8
			}
		}
		for i < chunkEnd {
			c := src[i]
			if c < 0x80 {
				ew := jsonEscapeWordHTML[c]
				switch ew >> 56 {
				case 1:
					out[pos] = c
					pos++
				case 2:
					binary.LittleEndian.PutUint16(out[pos:], uint16(ew))
					pos += 2
				default:
					binary.LittleEndian.PutUint32(out[pos:], uint32(ew))
					binary.LittleEndian.PutUint16(out[pos+4:], uint16(ew>>32))
					pos += 6
				}
				i++
			} else {
				r, size := utf8.DecodeRune(src[i:])
				if r == utf8.RuneError && size == 1 {
					out[pos] = 0xEF
					out[pos+1] = 0xBF
					out[pos+2] = 0xBD
					pos += 3
					i++
				} else if r == '\u2028' || r == '\u2029' {
					binary.LittleEndian.PutUint32(out[pos:], u202PrefixLE)
					out[pos+4] = '2'
					out[pos+5] = encodeHexDigits[r&0xF]
					pos += 6
					i += size
				} else {
					out[pos] = src[i]
					out[pos+1] = src[i+1]
					if size >= 3 {
						out[pos+2] = src[i+2]
						if size == 4 {
							out[pos+3] = src[i+3]
						}
					}
					pos += size
					i += size
				}
			}
		}
		if i >= n {
			out[pos] = '"'
			return out[:pos+1]
		}
		dst = out[:pos]
	}
	return append(dst, '"')
}

//go:noinline
func appendEncodedJSONBytesCleanUTF8(dst, src []byte, first int, escapeHTML bool) []byte {
	start := first
	for i := first; i < len(src); {
		if escapeHTML {
			i = scanEncodedHTMLSyntaxFast(src, i)
		} else {
			i = scanStringSyntax(src, i)
		}
		if i >= len(src) {
			break
		}
		c := src[i]
		dst = append(dst, src[start:i]...)
		ew := jsonEscapeWordHTML[c]
		if ew>>56 == 2 {
			dst = append(dst, '\\', byte(ew>>8))
		} else {
			dst = append(dst, '\\', 'u', '0', '0', encodeHexDigits[c>>4], encodeHexDigits[c&0xF])
		}
		i++
		start = i
	}
	dst = append(dst, src[start:]...)
	return append(dst, '"')
}

// appendEncodedJSONBytesExact encodes src[first:] plus the closing quote into
// dst without speculative over-allocation, guaranteeing zero allocations when
// cap(dst) matches the exact encoded length.
//
//go:noinline
func appendEncodedJSONBytesExact(dst, src []byte, first int, escapeHTML bool) []byte {
	start := first
	for i := first; i < len(src); {
		if escapeHTML {
			i = scanEncodedHTMLSpecialFast(src, i)
		} else {
			i = scanStringSpecial(src, i)
		}
		if i >= len(src) {
			break
		}
		if i > start {
			dst = append(dst, src[start:i]...)
		}
		c := src[i]
		if c < 0x80 {
			ew := jsonEscapeWordHTML[c]
			if ew>>56 == 2 {
				dst = append(dst, '\\', byte(ew>>8))
			} else {
				dst = append(dst, '\\', 'u', '0', '0', encodeHexDigits[c>>4], encodeHexDigits[c&0xF])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRune(src[i:])
		if r == utf8.RuneError && size == 1 {
			dst = append(dst, 0xEF, 0xBF, 0xBD)
			i++
			start = i
			continue
		}
		if r == '\u2028' || r == '\u2029' {
			dst = append(dst, '\\', 'u', '2', '0', '2', encodeHexDigits[r&0xF])
			i += size
			start = i
			continue
		}
		dst = append(dst, src[i:i+size]...)
		i += size
		start = i
	}
	dst = append(dst, src[start:]...)
	return append(dst, '"')
}
