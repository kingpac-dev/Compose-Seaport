//go:build windows

package main

import (
	"fmt"
	"os"
)

func acquireExclusiveLock(lockPath string) (*os.File, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("upgrade lock exists: %w", err)
	}
	return f, nil
}

func releaseExclusiveLock(f *os.File) {
	if f == nil {
		return
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
}
