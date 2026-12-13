//go:build !unix

package researchlock

import "os"

func tryLock(f *os.File) (bool, error) { return true, nil }
func lockBlocking(f *os.File) error    { return nil }
func unlockFile(f *os.File)            {}
