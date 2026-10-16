package executor

// WriteRecord writes a record the way the executor does, so tests can stage
// what an earlier worker process left behind.
func WriteRecord(stateDir string, r *Record) error {
	return recordStore{root: stateDir}.write(r)
}
