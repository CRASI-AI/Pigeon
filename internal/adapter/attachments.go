// Lock-order contract (package adapter):
//   - Manager.mu guards runners, runs, draining, onDrained and
//     dispatchFinishedHook and workspaceSessionRefresher.
//   - runHandle.mu guards failCode, failDetail and nativeRef.
//   - runSink.mu guards sink-local state.
//   - Never nest these locks; hold at most one at a time.
//   - Never hold any of these locks across a Hub call.
//   - runSink's s.mu is released before any Hub or handle call.

package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"pigeon/internal/protocol"
)

type attachmentResolver interface {
	ResolveAttachmentArtifacts(ctx context.Context, missionID string, ids []string) ([]protocol.ImageAttachment, error)
}

// siblingContextProvider is the optional Hub capability that supplies bounded
// recent conclusions from other roles in the same mission. Narrow fake Hubs
// are not required to implement it.
type siblingContextProvider interface {
	RecentSiblingContext(ctx context.Context, missionID, excludeSlot string) (string, error)
}

// runningWorkspaceSessionFinder is the optional Hub capability that detects an
// external session already running in the same workspace. Narrow fake Hubs are
// not required to implement it.
type runningWorkspaceSessionFinder interface {
	ListRunningWorkspaceSessions(ctx context.Context, workspaceKey, excludeMissionID, excludeSlot string) ([]protocol.RunningWorkspaceSession, error)
}

func imageExtension(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/heic":
		return ".heic"
	default:
		return ""
	}
}

func materializeAttachmentDir(items []protocol.ImageAttachment) (string, []string, error) {
	dir, err := os.MkdirTemp("", "pigeon-attachments-*")
	if err != nil {
		return "", nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	paths := make([]string, 0, len(items))
	for index, item := range items {
		ext := imageExtension(item.MediaType)
		if ext == "" || len(item.Data) == 0 {
			return "", nil, errors.New("invalid image attachment")
		}
		path := filepath.Join(dir, fmt.Sprintf("attachment-%d%s", index+1, ext))
		if err := os.WriteFile(path, item.Data, 0o400); err != nil {
			return "", nil, err
		}
		if err := os.Chmod(path, 0o400); err != nil {
			return "", nil, err
		}
		paths = append(paths, path)
	}
	keep = true
	return dir, paths, nil
}
