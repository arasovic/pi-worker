//go:build darwin

package run

import (
	"bytes"
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// defaultProcessEnviron reads one process's environment from the
// kern.procargs2 buffer. Apple system programs expose no environment this way.
// That is expected and has no workaround.
func defaultProcessEnviron(pid int32) ([]string, error) {
	buf, err := unix.SysctlRaw("kern.procargs2", int(pid))
	if err != nil {
		return nil, err
	}
	return procargsEnvironment(buf), nil
}

// procargsEnvironment returns the environment from a kern.procargs2 buffer. The
// layout, measured on macOS, is a 4-byte little-endian argc, the exec path with
// its NUL, NUL padding to 8 bytes counted from offset 4, argc arguments, then the
// environment up to the first empty string. An argument may be empty. Any other
// layout returns nil, so it cannot produce a false match.
func procargsEnvironment(buf []byte) []string {
	if len(buf) < 4 {
		return nil
	}
	argc := int64(binary.LittleEndian.Uint32(buf[:4]))
	pathEnd := bytes.IndexByte(buf[4:], 0)
	if pathEnd < 0 {
		return nil
	}
	pathEnd += 4
	argvStart := 4 + roundup(pathEnd-4+1, 8)
	if argvStart > len(buf) {
		return nil
	}
	for _, b := range buf[pathEnd:argvStart] {
		if b != 0 {
			return nil
		}
	}
	chunks := bytes.Split(buf[argvStart:], []byte{0})
	if argc < 0 || argc > int64(len(chunks)) {
		return nil
	}
	i := int(argc)
	var env []string
	for ; i < len(chunks) && len(chunks[i]) > 0; i++ {
		env = append(env, string(chunks[i]))
	}
	return env
}

func roundup(n, multiple int) int {
	return (n + multiple - 1) / multiple * multiple
}
