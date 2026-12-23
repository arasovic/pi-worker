package pipin

import (
	"strings"

	"github.com/arasovic/pi-worker/internal/piversion"
)

// decoration is the white space and ASCII punctuation that can surround a word
// in Markdown.
const decoration = " \t\r!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~" + "`"

// markdownSites returns the sites of one Markdown file. A site is a semantic
// version that follows "Pi" on its line, or that starts the line after one
// whose last word is "Pi". The order of the two words matters. A line such as
// "Node 22.20.0 and [Pi]" records no Pi version.
func markdownSites(path string, lines []string) []Site {
	var sites []Site
	add := func(number int, site Site) {
		site.Path, site.Line = path, number
		sites = append(sites, site)
	}
	for i, line := range lines {
		if pi := strings.Index(line, "Pi"); pi >= 0 {
			for _, site := range versionsFrom(line, pi+len("Pi")) {
				add(i+1, site)
			}
		}
		if i+1 < len(lines) && endsWithPiWord(line) {
			if site, ok := leadingVersion(lines[i+1]); ok {
				add(i+2, site)
			}
		}
	}
	return sites
}

// versionsFrom returns every semantic version at or after start.
func versionsFrom(line string, start int) []Site {
	var found []Site
	for i := start; i < len(line); i++ {
		if site, ok := versionAt(line, i); ok {
			found = append(found, site)
			i = site.end - 1
		}
	}
	return found
}

// versionAt reads the version that starts at byte start. The whole run of
// version characters has to be a semantic version.
func versionAt(line string, start int) (Site, bool) {
	if start >= len(line) || !isDigit(line[start]) {
		return Site{}, false
	}
	end := start
	for end < len(line) && isVersionCharacter(line[end]) {
		end++
	}
	if !piversion.ValidSemanticVersion(line[start:end]) {
		return Site{}, false
	}
	return Site{Version: line[start:end], start: start, end: end}, true
}

func endsWithPiWord(line string) bool {
	before, found := strings.CutSuffix(strings.TrimRight(line, decoration), "Pi")
	return found && (before == "" || strings.IndexByte(decoration, before[len(before)-1]) >= 0)
}

// leadingVersion reads a version that is the first word of line, after any
// decoration and ordered list number.
func leadingVersion(line string) (Site, bool) {
	start := len(line) - len(strings.TrimLeft(line, decoration))
	number := start
	for number < len(line) && isDigit(line[number]) {
		number++
	}
	// "12. " and "12) " are list numbers.
	if number > start && number+1 < len(line) &&
		(line[number] == '.' || line[number] == ')') && (line[number+1] == ' ' || line[number+1] == '\t') {
		start = len(line) - len(strings.TrimLeft(line[number+1:], decoration))
	}
	return versionAt(line, start)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isVersionCharacter(c byte) bool {
	return isDigit(c) || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '.' || c == '-' || c == '+'
}
