// Package skills has the agent skill that comes with pi-worker.
package skills

import (
	"embed"
	"io/fs"
)

//go:embed pi-worker
var files embed.FS

// PiWorker is the directory of the skill.
var PiWorker, _ = fs.Sub(files, "pi-worker")
