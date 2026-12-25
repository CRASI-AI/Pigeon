package uds

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// RunningMarkerName records that a serve process is currently alive. If it is
// still present at the next startup, the previous process exited without a
// clean shutdown and the Hub must fail closed (persist Stop) before serving.
const RunningMarkerName = "pigeond.running"

// UncleanPreviousRun reports whether a running marker was left by a previous
// serve invocation.
func UncleanPreviousRun(dataDir string) (bool, error) {
	path := filepath.Join(dataDir, RunningMarkerName)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("uds: inspect running marker: %w", err)
	}
	if !st.Mode().IsRegular() {
		return false, errors.New("uds: running marker is not a regular file")
	}
	return true, nil
}

// MarkRunning atomically creates the mode-0600 running marker and returns an
// idempotent cleanup function to call only after a clean serve shutdown.
func MarkRunning(dataDir string) (func() error, error) {
	path := filepath.Join(dataDir, RunningMarkerName)
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return nil, errors.New("uds: running marker is not a regular file")
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("uds: replace running marker: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("uds: inspect running marker: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("uds: create running marker: %w", err)
	}
	if _, err := fmt.Fprintf(f, "%d\n", os.Getpid()); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("uds: write running marker: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("uds: sync running marker: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("uds: close running marker: %w", err)
	}
	removed := false
	return func() error {
		if removed {
			return nil
		}
		removed = true
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("uds: remove running marker: %w", err)
		}
		return nil
	}, nil
}
