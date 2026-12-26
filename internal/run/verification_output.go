package run

import (
	"fmt"
	"os"
	"unicode/utf8"
)

// The excerpt of a long output keeps its start and its end, to show both the
// first failure and the final state.
const (
	verifyHeadBytes  = 2 * 1024
	verifyTailBytes  = 6 * 1024
	verifyShortBytes = verifyHeadBytes + verifyTailBytes
)

// maxVerifyLog is the longest output that is kept whole. A check that prints
// without end, such as a script that repeats its question, would fill the disk.
const maxVerifyLog = 256 << 20

// verifyOutput collects what a check prints. It holds only the two ends of a
// long output in memory and streams the whole of it to a temporary log.
type verifyOutput struct {
	first []byte // the first verifyShortBytes, which is all of a short output
	last  []byte // the last verifyTailBytes
	total int64

	log *os.File // nil until the output is long, and when it cannot be kept whole
}

// long reports whether the output is longer than what a result carries whole.
func (o *verifyOutput) long() bool { return o.total > verifyShortBytes }

// Write never fails, because losing the log must not fail the check.
func (o *verifyOutput) Write(p []byte) (int, error) {
	wasLong := o.long()
	o.total += int64(len(p))
	if o.long() && !wasLong {
		o.log, _ = os.CreateTemp("", "pi-worker-verify-*.log")
		o.writeLog(o.first) // all of the output so far
	}
	if o.long() {
		o.writeLog(p)
	}
	if room := verifyShortBytes - len(o.first); room > 0 {
		o.first = append(o.first, p[:min(room, len(p))]...)
	}
	o.last = append(o.last, p...)
	if extra := len(o.last) - verifyTailBytes; extra > 0 {
		o.last = append(o.last[:0], o.last[extra:]...)
	}
	return len(p), nil
}

// writeLog gives the log up as soon as it cannot hold the whole output.
func (o *verifyOutput) writeLog(p []byte) {
	if o.log == nil {
		return
	}
	if _, err := o.log.Write(p); err != nil || o.total > maxVerifyLog {
		o.discardLog()
	}
}

// keepLog closes the log and returns its path, or "" when the log does not hold
// the whole output.
func (o *verifyOutput) keepLog() string {
	if o.log == nil || o.log.Close() != nil {
		return ""
	}
	path := o.log.Name()
	o.log = nil
	return path
}

// discardLog removes the log unless keepLog gave it away.
func (o *verifyOutput) discardLog() {
	if o.log != nil {
		o.log.Close()
		os.Remove(o.log.Name())
		o.log = nil
	}
}

// String returns a short output whole and the two ends of a long one around a
// mark that counts the bytes left out. A cut moves inward to a rune boundary,
// so neither end is ever longer than its limit.
func (o *verifyOutput) String() string {
	if !o.long() {
		return string(o.first)
	}
	head := verifyHeadBytes
	for head > 0 && !utf8.RuneStart(o.first[head]) {
		head--
	}
	tail := o.last
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	elided := o.total - int64(head) - int64(len(tail))
	return fmt.Sprintf("%s\n[... %d bytes elided ...]\n%s", o.first[:head], elided, tail)
}
