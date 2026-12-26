// Package skillinstall reads the receipt that the npm installer writes when it
// installs the pi-worker skill, and compares it with the files on disk. It also
// looks for installs that the receipt does not name. It never changes a file.
package skillinstall
