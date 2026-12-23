// Package bgtest holds the test support shared by background and the packages
// below it: the fake Pi and pi-worker builds, process probes and a reader of
// the admission state. It imports none of those packages, so their in-package
// tests can use it.
package bgtest
