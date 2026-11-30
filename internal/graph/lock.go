package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Lock takes an exclusive, non-blocking lock for building project's graph under home. ok is
// false, with no error, when another process is already building it.
func Lock(home, project string) (release func(), ok bool, err error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, false, err
	}
	sum := sha256.Sum256([]byte(project))
	f, err := os.OpenFile(filepath.Join(home, "graph-"+hex.EncodeToString(sum[:6])+".lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G304: the lock path is under INSCRIBE_HOME
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // G115: a file descriptor fits in int
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // G115: a file descriptor fits in int
		_ = f.Close()
	}, true, nil
}
