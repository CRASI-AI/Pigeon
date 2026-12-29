//go:build unix

package core

import (
	"bytes"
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

const MaxMissionImageBytes = 10 << 20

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

func allowedImageMediaType(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/heic":
		return true
	default:
		return false
	}
}

func imageBytesMatchMediaType(mediaType string, data []byte) bool {
	switch mediaType {
	case "image/png":
		return len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	case "image/jpeg":
		return len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff
	case "image/webp":
		return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	case "image/heic":
		if len(data) < 12 || string(data[4:8]) != "ftyp" {
			return false
		}
		switch string(data[8:12]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "hevm", "hevs", "mif1", "msf1":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func (h *Hub) checkMissionImageUploadTx(ctx context.Context, q *store.Queries, missionID string) *protocol.Error {
	ctrl, err := q.GetControl(ctx)
	if err != nil {
		return protocol.E(protocol.CodeUnavailable, "control state unavailable")
	}
	if ctrl.Stopped {
		return protocol.E(protocol.CodeStopped, "hub is stopped")
	}
	m, err := q.GetMission(ctx, missionID)
	if errors.Is(err, store.ErrNotFound) {
		return protocol.E(protocol.CodeNotFound, "mission not found")
	}
	if err != nil {
		return protocol.E(protocol.CodeUnavailable, "mission unavailable")
	}
	if m.State == "archived" {
		return protocol.E(protocol.CodeDenied, "mission is archived")
	}
	return nil
}

func (h *Hub) publishImageObject(data []byte, digest string) *protocol.Error {
	dest := filepath.Join(h.opts.ObjectsDir, digest)
	if info, err := os.Lstat(dest); err == nil {
		if !info.Mode().IsRegular() || info.Size() != int64(len(data)) {
			return protocol.E(protocol.CodeArtifactUnavailable, "image object conflicts with immutable storage")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return protocol.E(protocol.CodeArtifactUnavailable, "image object is unavailable")
	}
	tmp, err := os.CreateTemp(h.opts.ObjectsDir, ".tmp-*")
	if err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "cannot create image staging object")
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "image object could not be written")
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "image object could not be persisted")
	}
	if err := tmp.Chmod(0o400); err != nil {
		_ = tmp.Close()
		return protocol.E(protocol.CodeArtifactUnavailable, "image object permissions could not be secured")
	}
	if err := tmp.Close(); err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "image object could not be persisted")
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return protocol.E(protocol.CodeArtifactUnavailable, "image object could not be published")
	}
	keep = true
	if d, err := os.Open(h.opts.ObjectsDir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// UploadMissionImage validates and stores one immutable mission image. The
// bytes are content-addressed through the existing objects/<sha256> store and
// artifacts table; an identical digest in the same mission is idempotent.
func (h *Hub) UploadMissionImage(
	ctx context.Context, missionID, mediaType string, data []byte,
) (protocol.UploadedAttachment, error) {
	if !protocol.IsSafeRef(missionID, 128) {
		return protocol.UploadedAttachment{}, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if !allowedImageMediaType(mediaType) {
		return protocol.UploadedAttachment{}, protocol.E(protocol.CodeInvalidArgument, "unsupported image media type")
	}
	if len(data) == 0 {
		return protocol.UploadedAttachment{}, protocol.E(protocol.CodeInvalidArgument, "image body is empty")
	}
	if len(data) > MaxMissionImageBytes {
		return protocol.UploadedAttachment{}, protocol.E(protocol.CodeArtifactTooLarge, "image exceeds 10 MiB")
	}
	if !imageBytesMatchMediaType(mediaType, data) {
		return protocol.UploadedAttachment{}, protocol.E(protocol.CodeInvalidArgument, "image bytes do not match the declared media type")
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	var preflight *protocol.Error
	if err := h.st.Read(ctx, func(q *store.Queries) error {
		preflight = h.checkMissionImageUploadTx(ctx, q, missionID)
		if preflight != nil {
			return preflight
		}
		return nil
	}); err != nil {
		if preflight != nil {
			return protocol.UploadedAttachment{}, preflight
		}
		return protocol.UploadedAttachment{}, protocol.E(protocol.CodeUnavailable, "mission unavailable")
	}
	if pe := h.publishImageObject(data, digest); pe != nil {
		return protocol.UploadedAttachment{}, pe
	}
	var out protocol.UploadedAttachment
	err := h.st.Write(ctx, func(q *store.Queries) error {
		if pe := h.checkMissionImageUploadTx(ctx, q, missionID); pe != nil {
			return pe
		}
		existing, err := q.FindArtifactByDigest(ctx, missionID, digest)
		switch {
		case err == nil:
			if !allowedImageMediaType(existing.MediaType) {
				return protocol.E(protocol.CodeInvalidArgument, "existing artifact with this digest is not an image")
			}
			if existing.Bytes != int64(len(data)) {
				return protocol.E(protocol.CodeArtifactSizeMismatch, "existing image size disagrees")
			}
			out = protocol.UploadedAttachment{
				ID: existing.ID, MediaType: existing.MediaType,
				Bytes: existing.Bytes, Digest: existing.Digest,
			}
			return nil
		case errors.Is(err, store.ErrNotFound):
		default:
			return err
		}
		artifactID, err := idOrError("art")
		if err != nil {
			return err
		}
		if err := q.InsertArtifact(ctx, store.Artifact{
			ID: artifactID, MissionID: missionID, Digest: digest, Bytes: int64(len(data)),
			MediaType: mediaType, ObjectKey: digest, SourcePath: "mission-image",
			CreatedAt: h.nowMS(),
		}); err != nil {
			return err
		}
		out = protocol.UploadedAttachment{
			ID: artifactID, MediaType: mediaType,
			Bytes: int64(len(data)), Digest: digest,
		}
		return nil
	})
	if err != nil {
		return protocol.UploadedAttachment{}, err
	}
	return out, nil
}

func (h *Hub) readImageArtifactObject(a store.Artifact) (string, []byte, error) {
	if !allowedImageMediaType(a.MediaType) {
		return "", nil, protocol.E(protocol.CodeInvalidArgument, "artifact media type is not an allowed image type")
	}
	if a.Bytes <= 0 || a.Bytes > MaxMissionImageBytes {
		return "", nil, protocol.E(protocol.CodeArtifactUnavailable, "image artifact size is invalid")
	}
	if !isHexDigest(a.ObjectKey) || a.ObjectKey != a.Digest {
		return "", nil, protocol.E(protocol.CodeArtifactUnavailable, "image artifact object is unavailable")
	}
	objectPath := filepath.Join(h.opts.ObjectsDir, a.ObjectKey)
	info, statErr := os.Lstat(objectPath)
	if statErr != nil || !info.Mode().IsRegular() || info.Size() != a.Bytes {
		return "", nil, protocol.E(protocol.CodeArtifactUnavailable, "image artifact object is unavailable")
	}
	f, openErr := os.Open(objectPath)
	if openErr != nil {
		return "", nil, protocol.E(protocol.CodeArtifactUnavailable, "image artifact object is unavailable")
	}
	defer f.Close()
	data, readErr := io.ReadAll(io.LimitReader(f, MaxMissionImageBytes+1))
	if readErr != nil || len(data) == 0 || len(data) > MaxMissionImageBytes || int64(len(data)) != a.Bytes {
		return "", nil, protocol.E(protocol.CodeArtifactUnavailable, "image artifact object is unavailable")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != a.Digest || !imageBytesMatchMediaType(a.MediaType, data) {
		return "", nil, protocol.E(protocol.CodeArtifactUnavailable, "image artifact integrity check failed")
	}
	return a.MediaType, data, nil
}

func (h *Hub) imageArtifactMetadata(ctx context.Context, id string) (store.Artifact, *protocol.Error) {
	if !artifactIDRE.MatchString(id) {
		return store.Artifact{}, protocol.E(protocol.CodeInvalidArgument, "artifact id is invalid")
	}
	var a store.Artifact
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		a, e = q.GetArtifact(ctx, id)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return store.Artifact{}, protocol.E(protocol.CodeNotFound, "artifact not found")
	}
	if err != nil {
		return store.Artifact{}, protocol.E(protocol.CodeUnavailable, "artifact metadata unavailable")
	}
	if !allowedImageMediaType(a.MediaType) {
		return store.Artifact{}, protocol.E(protocol.CodeInvalidArgument, "artifact media type is not an allowed image type")
	}
	return a, nil
}

// ReadImageArtifact returns only immutable image artifacts from the allowed
// MIME whitelist. Non-image objects are rejected before any bytes are read.
func (h *Hub) ReadImageArtifact(ctx context.Context, artifactID string) (string, []byte, error) {
	a, pe := h.imageArtifactMetadata(ctx, artifactID)
	if pe != nil {
		return "", nil, pe
	}
	return h.readImageArtifactObject(a)
}

// ResolveAttachmentArtifacts verifies every attachment belongs to missionID
// and is a valid immutable image, returning its bytes for one execution only.
func (h *Hub) ResolveAttachmentArtifacts(ctx context.Context, missionID string, ids []string) ([]protocol.ImageAttachment, error) {
	if !protocol.IsSafeRef(missionID, 128) {
		return nil, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	if len(ids) == 0 {
		return []protocol.ImageAttachment{}, nil
	}
	if len(ids) > 4 {
		return nil, protocol.E(protocol.CodeInvalidArgument, "a message may carry at most 4 images")
	}
	seen := make(map[string]struct{}, len(ids))
	artifacts := make([]store.Artifact, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if !artifactIDRE.MatchString(id) {
			return nil, protocol.E(protocol.CodeInvalidArgument, "attachment id is invalid")
		}
		if _, ok := seen[id]; ok {
			return nil, protocol.E(protocol.CodeInvalidArgument, "attachment ids must be unique")
		}
		seen[id] = struct{}{}
		var a store.Artifact
		err := h.st.Read(ctx, func(q *store.Queries) error {
			var e error
			a, e = q.GetArtifact(ctx, id)
			return e
		})
		if errors.Is(err, store.ErrNotFound) {
			return nil, protocol.E(protocol.CodeNotFound, "attachment not found")
		}
		if err != nil {
			return nil, protocol.E(protocol.CodeUnavailable, "attachment metadata unavailable")
		}
		if a.MissionID != missionID {
			return nil, protocol.E(protocol.CodeDenied, "attachment does not belong to this mission")
		}
		if !allowedImageMediaType(a.MediaType) {
			return nil, protocol.E(protocol.CodeInvalidArgument, "attachment is not an allowed image")
		}
		artifacts = append(artifacts, a)
	}
	out := make([]protocol.ImageAttachment, 0, len(artifacts))
	for _, a := range artifacts {
		mediaType, data, err := h.readImageArtifactObject(a)
		if err != nil {
			return nil, err
		}
		out = append(out, protocol.ImageAttachment{
			ID: a.ID, MediaType: mediaType, Digest: a.Digest, Bytes: a.Bytes, Data: data,
		})
	}
	return out, nil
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
