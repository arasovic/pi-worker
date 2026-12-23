package admission

// The state file of a directory without the locking and reaping of a Gate.

func statePath(root string) string { return newStateFile(root).path() }

func loadState(root string) (state, error) { return newStateFile(root).load() }

func saveState(root string, s state) error { return newStateFile(root).save(s) }

func validateState(s state) error { return s.validate() }
