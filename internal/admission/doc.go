// Package admission limits how many prompts run at once across processes.
//
// A Gate keeps a queue of tickets in one state file under a file lock. A
// process enqueues a batch, waits until each ticket reaches the front and a slot
// is free, and releases the lease when the prompt ends. A ticket whose owner
// process is gone is removed by the next process that touches the queue.
package admission
