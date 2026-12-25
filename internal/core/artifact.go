//go:build unix

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

type artifactCopy struct {
	digest    string
	bytes     int64
	objectKey string
	relPath   string
}

func isHexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	if err != nil {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// relativeStagingPath only accepts a path inside the configured staging root.
// Path components named ".." are rejected rather than normalized away.
func relativeStagingPath(root, input string) (string, *protocol.Error) {
	root = filepath.Clean(root)
	for _, part := range strings.Split(filepath.ToSlash(input), "/") {
		if part == ".." {
			return "", protocol.E(protocol.CodeArtifactPathInvalid, "staged_path escapes the staging root")
		}
	}
	abs := filepath.Clean(input)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", protocol.E(protocol.CodeArtifactPathInvalid, "staged_path is outside the staging root")
	}
	return rel, nil
}

func openNoSymlink(rootDir, rel string) (*os.File, *unix.Stat_t, *protocol.Error) {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "..") {
		return nil, nil, protocol.E(protocol.CodeArtifactPathInvalid, "staged_path is invalid")
	}
	rootFD, err := unix.Open(rootDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, protocol.E(protocol.CodeArtifactUnavailable, "staging root is unavailable")
	}
	cur := rootFD
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			_ = unix.Close(cur)
			return nil, nil, protocol.E(protocol.CodeArtifactPathInvalid, "staged_path is invalid")
		}
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		fd, openErr := unix.Openat(cur, part, flags, 0)
		if openErr != nil {
			// On Darwin an intermediate symlink opened with
			// O_DIRECTORY|O_NOFOLLOW can surface as ENOTDIR rather than
			// ELOOP. The open still failed; classify it only for a stable
			// caller-facing code by lstat'ing without following.
			if errors.Is(openErr, unix.ENOTDIR) {
				var lst unix.Stat_t
				if lstErr := unix.Fstatat(cur, part, &lst, unix.AT_SYMLINK_NOFOLLOW); lstErr == nil &&
					uint32(lst.Mode)&unix.S_IFMT == unix.S_IFLNK {
					_ = unix.Close(cur)
					return nil, nil, protocol.E(protocol.CodeArtifactSymlink, "staged_path contains a symbolic link")
				}
			}
			_ = unix.Close(cur)
			if errors.Is(openErr, unix.ELOOP) {
				return nil, nil, protocol.E(protocol.CodeArtifactSymlink, "staged_path contains a symbolic link")
			}
			return nil, nil, protocol.E(protocol.CodeArtifactUnavailable, "staged_path is unavailable")
		}
		var st unix.Stat_t
		if statErr := unix.Fstat(fd, &st); statErr != nil {
			_ = unix.Close(fd)
			_ = unix.Close(cur)
			return nil, nil, protocol.E(protocol.CodeArtifactUnavailable, "staged_path is unavailable")
		}
		typ := uint32(st.Mode) & unix.S_IFMT
		if i < len(parts)-1 {
			if typ != unix.S_IFDIR {
				_ = unix.Close(fd)
				_ = unix.Close(cur)
				return nil, nil, protocol.E(protocol.CodeArtifactPathInvalid, "staged_path traverses a non-directory")
			}
			_ = unix.Close(cur)
			cur = fd
			continue
		}
		_ = unix.Close(cur)
		if typ == unix.S_IFLNK {
			_ = unix.Close(fd)
			return nil, nil, protocol.E(protocol.CodeArtifactSymlink, "staged_path is a symbolic link")
		}
		if typ != unix.S_IFREG {
			_ = unix.Close(fd)
			return nil, nil, protocol.E(protocol.CodeArtifactPathInvalid, "staged_path is not a regular file")
		}
		return os.NewFile(uintptr(fd), "staged-artifact"), &st, nil
	}
	_ = unix.Close(cur)
	return nil, nil, protocol.E(protocol.CodeArtifactPathInvalid, "staged_path is invalid")
}

// securedArtifactCopy opens every path component with O_NOFOLLOW, checks the
// final regular file, and copies from that same open descriptor while hashing.
// No path is re-resolved between validation, hashing, and bytes written.
func (h *Hub) securedArtifactCopy(stagedPath, expectedDigest string) (artifactCopy, *protocol.Error) {
	if !isHexDigest(expectedDigest) {
		return artifactCopy{}, protocol.E(protocol.CodeInvalidArgument, "digest is invalid")
	}
	rel, pe := relativeStagingPath(h.opts.StagingDir, stagedPath)
	if pe != nil {
		return artifactCopy{}, pe
	}
	f, st, pe := openNoSymlink(h.opts.StagingDir, rel)
	if pe != nil {
		return artifactCopy{}, pe
	}
	defer f.Close()

	if st.Size < 0 || st.Size > h.opts.MaxArtifactBytes {
		return artifactCopy{}, protocol.E(protocol.CodeArtifactTooLarge, "artifact exceeds the configured byte limit")
	}
	tmp, err := os.CreateTemp(h.opts.ObjectsDir, ".tmp-*")
	if err != nil {
		return artifactCopy{}, protocol.E(protocol.CodeArtifactUnavailable, "cannot create object staging file")
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	hsh := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hsh), io.LimitReader(f, h.opts.MaxArtifactBytes+1))
	if err != nil {
		_ = tmp.Close()
		return artifactCopy{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact read failed")
	}
	if n > h.opts.MaxArtifactBytes {
		_ = tmp.Close()
		return artifactCopy{}, protocol.E(protocol.CodeArtifactTooLarge, "artifact exceeds the configured byte limit")
	}
	got := hex.EncodeToString(hsh.Sum(nil))
	if got != expectedDigest {
		_ = tmp.Close()
		return artifactCopy{}, protocol.E(protocol.CodeArtifactDigestMismatch, "artifact bytes do not match the declared sha256 digest")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return artifactCopy{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be persisted")
	}
	if err := tmp.Chmod(0o400); err != nil {
		_ = tmp.Close()
		return artifactCopy{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact permissions could not be secured")
	}
	if err := tmp.Close(); err != nil {
		return artifactCopy{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be persisted")
	}
	dest := filepath.Join(h.opts.ObjectsDir, got)
	if err := os.Rename(tmpPath, dest); err != nil {
		return artifactCopy{}, protocol.E(protocol.CodeArtifactUnavailable, "artifact could not be published")
	}
	keep = true
	if d, e := os.Open(h.opts.ObjectsDir); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	_ = rel
	return artifactCopy{digest: got, bytes: n, objectKey: got, relPath: filepath.ToSlash(rel)}, nil
}

func (h *Hub) handleReportArtifact(ctx context.Context, claims tokenClaims, req *protocol.Request) (protocol.Receipt, error) {
	b := req.Body.(*protocol.ReportArtifact)
	if r, ok, pe := h.findExistingReceipt(ctx, claims, req); pe != nil {
		return protocol.Receipt{}, pe
	} else if ok {
		return r, nil
	}
	if b.Size != nil && *b.Size < 0 {
		return protocol.Receipt{}, protocol.E(protocol.CodeInvalidArgument, "artifact size cannot be negative")
	}
	cp, pe := h.securedArtifactCopy(b.StagedPath, b.Digest)
	if pe != nil {
		return protocol.Receipt{}, pe
	}
	if b.Size != nil && *b.Size != cp.bytes {
		return protocol.Receipt{}, protocol.E(protocol.CodeArtifactSizeMismatch, "artifact size does not match the declared size")
	}

	var resp protocol.Receipt
	err := h.st.Write(ctx, func(q *store.Queries) error {
		_, sess, run, pe := h.bindRequestTx(ctx, q, claims, req)
		if pe != nil {
			return pe
		}
		if r, ok, pe := h.existingReceiptTx(ctx, q, claims, req); pe != nil {
			return pe
		} else if ok {
			resp = r
			return nil
		}
		if pe := h.requireRunActive(run); pe != nil {
			return pe
		}
		parent, pe := h.parentForRequest(ctx, q, req)
		if pe != nil {
			return pe
		}
		if pe := h.claimTurn(ctx, q, &sess, &run, req); pe != nil {
			return pe
		}
		limits, err := parseLimits(run.LimitsJSON)
		if err != nil {
			return protocol.E(protocol.CodeInternal, "run limits are unreadable")
		}
		now := h.nowMS()
		opID, err := idOrError("op")
		if err != nil {
			return err
		}
		msgID, err := idOrError("msg")
		if err != nil {
			return err
		}
		artifactID := ""
		existing, err := q.FindArtifactByDigest(ctx, req.MissionID, cp.digest)
		switch {
		case err == nil:
			artifactID = existing.ID
			// The immutable object is content-addressed. If metadata claims a
			// different byte count for the same digest, the request is invalid.
			if existing.Bytes != cp.bytes {
				return protocol.E(protocol.CodeArtifactSizeMismatch, "existing artifact size disagrees")
			}
		case errors.Is(err, store.ErrNotFound):
			artifactID, err = idOrError("art")
			if err != nil {
				return err
			}
			if err := q.InsertArtifact(ctx, store.Artifact{
				ID: artifactID, MissionID: req.MissionID, Digest: cp.digest, Bytes: cp.bytes,
				MediaType: b.MediaType, ObjectKey: cp.objectKey, SourcePath: cp.relPath,
				CreatedAt: now,
			}); err != nil {
				return err
			}
		default:
			return err
		}
		result := map[string]any{
			"kind": "artifact", "message_id": msgID, "artifact_id": artifactID,
			"digest": cp.digest, "bytes": cp.bytes, "media_type": b.MediaType,
			"budget": budgetView(run, limits),
		}
		if err := q.InsertMessage(ctx, store.Message{
			ID: msgID, MissionID: req.MissionID, RunID: req.RunID, SessionID: req.SessionID,
			TurnID: req.TurnID, AuthorID: claims.ActorID, Kind: "report.artifact",
			BodyJSON: string(marshalRaw(req.Body)), EntityRef: artifactID, OpID: opID, CreatedAt: now,
		}); err != nil {
			return err
		}
		evt := &store.Event{
			MissionID: req.MissionID, Kind: "message.appended", EntityRef: msgID, EntityRev: 1, OpID: opID,
			ProjectionJSON: string(marshalRaw(map[string]any{"message_id": msgID, "kind": "report.artifact", "artifact_id": artifactID})), At: now,
		}
		if err := q.AppendEvent(ctx, evt); err != nil {
			return err
		}
		resp = protocol.NewReceipt(req.MsgID, opID, protocol.StatusOK, result, evt.Seq)
		if err := h.insertOperationTx(ctx, q, claims, req, opID, parent.Depth, "completed", resp, now); err != nil {
			return err
		}
		if err := q.SaveSession(ctx, sess); err != nil {
			return err
		}
		if err := q.SaveRun(ctx, run); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return protocol.Receipt{}, err
	}
	return resp, nil
}

// cleanupTempObjects removes only .tmp-* regular files left by a crash while
// publishing an immutable object. Final objects without DB references are
// intentionally left for a later reference-count sweep.
func (h *Hub) cleanupTempObjects() (int, error) {
	entries, err := os.ReadDir(h.opts.ObjectsDir)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".tmp-") || e.Type().IsDir() {
			continue
		}
		if err := os.Remove(filepath.Join(h.opts.ObjectsDir, e.Name())); err == nil {
			n++
		}
	}
	return n, nil
}
