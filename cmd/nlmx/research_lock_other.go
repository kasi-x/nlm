//go:build !unix

package main

import "os"

// Without flock there is no cross-process queue; research calls proceed.
func tryLock(f *os.File) (bool, error) { return true, nil }
func lockBlocking(f *os.File) error    { return nil }
func unlockFile(f *os.File)            {}
