// Package runlog keeps the on-disk record of each run and reads it back.
//
// The writer appends one line per event while a run is in flight, so a run that
// is killed without warning still leaves its history. A record that has no
// finish line is a run that did not finish. A Reader lists the records, reports
// the interrupted runs and names processes that survived a run that is over.
package runlog
