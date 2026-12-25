// Package uds is Pigeon's private local Unix-domain-socket transport. It never
// listens on a TCP port and never consults an HTTP proxy.
package uds

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const (
	SocketName = "pigeond.sock"
	LockName   = "pigeond.lock"
)

var ErrAlreadyRunning = errors.New("uds: another pigeond already holds the instance lock")

type InstanceLock struct {
	f *os.File
}

// PrepareDataDir creates a private data directory or tightens an existing
// directory to 0700. A symlink is rejected so the 0700 guarantee is real.
func PrepareDataDir(dataDir string) (string, error) {
	if dataDir == "" {
		return "", errors.New("uds: empty data directory")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("uds: resolve data directory: %w", err)
	}
	if st, err := os.Lstat(abs); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("uds: data directory must not be a symbolic link")
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("uds: create data directory: %w", err)
	}
	if err := os.Chmod(abs, 0o700); err != nil {
		return "", fmt.Errorf("uds: secure data directory: %w", err)
	}
	st, err := os.Lstat(abs)
	if err != nil || !st.IsDir() {
		return "", errors.New("uds: data directory is not a directory")
	}
	return abs, nil
}

// AcquireInstanceLock takes a non-blocking exclusive flock. The second
// process fails rather than becoming a second Hub/dispatcher.
func AcquireInstanceLock(dataDir string) (*InstanceLock, error) {
	abs, err := PrepareDataDir(dataDir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(abs, LockName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("uds: open instance lock: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("uds: secure instance lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("uds: acquire instance lock: %w", err)
	}
	return &InstanceLock{f: f}, nil
}

func (l *InstanceLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	err := l.f.Close()
	l.f = nil
	return err
}
