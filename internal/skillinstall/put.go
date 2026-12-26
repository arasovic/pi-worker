package skillinstall

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/skills"
)

// put lets write make what belongs at place. That happens beside it, so an
// interrupt leaves there what was there or what belongs there, or nothing until
// settle puts back what was there. The next receipt has to be there before,
// because it tells Install to call settle.
func put(place string, write func(path string) error) error {
	next, previous := beside(place)
	if err := os.MkdirAll(filepath.Dir(place), 0o755); err != nil {
		return err
	}
	for _, path := range []string{next, previous} {
		if _, err := os.Lstat(path); err == nil {
			return &fs.PathError{Op: "create", Path: path, Err: fs.ErrExist}
		}
	}
	if err := write(next); err != nil {
		return errors.Join(err, settle(place))
	}
	if err := os.Rename(place, previous); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(err, settle(place))
	}
	if err := os.Rename(next, place); err != nil {
		return errors.Join(err, settle(place))
	}
	// The next install tries again to remove what cannot be removed now.
	_ = settle(place)
	return nil
}

// settle ends a put that was interrupted.
func settle(place string) error {
	next, previous := beside(place)
	if _, err := os.Lstat(place); errors.Is(err, fs.ErrNotExist) {
		if err := os.Rename(previous, place); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return errors.Join(os.RemoveAll(next), os.RemoveAll(previous))
}

// beside returns where put makes the next content of place and where it moves
// the previous one.
func beside(place string) (next, previous string) {
	hidden := filepath.Join(filepath.Dir(place), "."+filepath.Base(place))
	return hidden + ".next", hidden + ".previous"
}

func writeSkill(path string) error {
	return os.CopyFS(path, skills.PiWorker)
}

// linkInto returns a function that makes a relative link to the skill in home.
func linkInto(home string) func(path string) error {
	return func(path string) error {
		// The system follows the link from the real directory, which is another
		// one when a directory above is a link.
		destination, err := filepath.Rel(realPath(filepath.Dir(path)), canonicalPlace(realPath(home)))
		if err != nil {
			return err
		}
		return os.Symlink(destination, path)
	}
}

// realPath resolves the links in path as far as path exists.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Join(realPath(filepath.Dir(path)), filepath.Base(path))
}

// bundledFiles lists the files of the skill that writeSkill writes.
func bundledFiles() ([]FileHash, error) {
	var files []FileHash
	err := fs.WalkDir(skills.PiWorker, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(skills.PiWorker, path)
		files = append(files, FileHash{Path: path, SHA256: hashOf(data)})
		return err
	})
	return files, err
}
