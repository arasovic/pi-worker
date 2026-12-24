package pi

import "unicode/utf8"

// TruncateUTF8 returns s unchanged when it has at most limit bytes. It cuts a
// longer s to limit bytes and then drops trailing bytes until the result is
// valid UTF-8, so no rune is split.
func TruncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := s[:limit]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}
