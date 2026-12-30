package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

const (
	defaultPairingTTLSeconds = 180
	maxPairingTTLSeconds     = 180
	deviceTokenBytes         = 32
)

type CreatePairingInput struct {
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
	Name       string `json:"name,omitempty"`
	Platform   string `json:"platform,omitempty"`
}

type DeleteDeviceResult struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

type PruneRevokedDevicesResult struct {
	Deleted int64 `json:"deleted"`
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func deviceView(d store.Device) protocol.DeviceView {
	return protocol.DeviceView{
		ID:         d.ID,
		Name:       d.Name,
		Platform:   d.Platform,
		APNSToken:  d.APNSToken,
		RevokedAt:  nowRFC(d.RevokedAt),
		LastSeenAt: nowRFC(d.LastSeenAt),
		Active:     d.RevokedAt == 0,
	}
}

// CreatePairing issues one short-lived, high-entropy pairing code. Only the
// SHA-256 digest is persisted; the plaintext is returned to the local admin
// caller once and must never be logged.
func (h *Hub) CreatePairing(ctx context.Context, in CreatePairingInput) (protocol.Pairing, error) {
	ttl := in.TTLSeconds
	if ttl == 0 {
		ttl = defaultPairingTTLSeconds
	}
	if ttl < 1 || ttl > maxPairingTTLSeconds {
		return protocol.Pairing{}, protocol.E(protocol.CodeInvalidArgument, "ttl_seconds must be between 1 and 180")
	}
	if in.Name != "" && !protocol.IsSafeRef(in.Name, 128) {
		return protocol.Pairing{}, protocol.E(protocol.CodeInvalidArgument, "name is invalid")
	}
	if in.Platform != "" && !protocol.IsSafeRef(in.Platform, 64) {
		return protocol.Pairing{}, protocol.E(protocol.CodeInvalidArgument, "platform is invalid")
	}
	code, err := randomToken(24)
	if err != nil {
		return protocol.Pairing{}, protocol.E(protocol.CodeInternal, "pairing code could not be generated")
	}
	now := h.nowMS()
	expiresAt := now + ttl*1000
	err = h.st.Write(ctx, func(q *store.Queries) error {
		if err := q.DeleteExpiredPairings(ctx, now); err != nil {
			return err
		}
		return q.InsertPairing(ctx, hashSecret(code), expiresAt, in.Name, in.Platform, now)
	})
	if err != nil {
		return protocol.Pairing{}, protocol.E(protocol.CodeUnavailable, "pairing code could not be persisted")
	}
	return protocol.Pairing{Code: code, ExpiresAt: nowRFC(expiresAt), TTLSeconds: ttl}, nil
}

// CompletePairing exchanges a one-time code for a device bearer token. The
// code consumption and device insertion share one SQLite transaction, so a
// racing second attempt can never succeed. The plaintext token appears only in
// this response; only its SHA-256 digest is stored.
func (h *Hub) CompletePairing(ctx context.Context, in protocol.PairCompleteRequest) (protocol.PairCompleteResponse, error) {
	if in.Code == "" || len(in.Code) > 256 || !protocol.IsSafeRef(in.Code, 256) {
		return protocol.PairCompleteResponse{}, protocol.E(protocol.CodeInvalidArgument, "pairing code is required")
	}
	if in.Name != "" && !protocol.IsSafeRef(in.Name, 128) {
		return protocol.PairCompleteResponse{}, protocol.E(protocol.CodeInvalidArgument, "name is invalid")
	}
	if in.Platform != "" && !protocol.IsSafeRef(in.Platform, 64) {
		return protocol.PairCompleteResponse{}, protocol.E(protocol.CodeInvalidArgument, "platform is invalid")
	}
	deviceID, err := idOrError("dev")
	if err != nil {
		return protocol.PairCompleteResponse{}, err
	}
	token, err := randomToken(deviceTokenBytes)
	if err != nil {
		return protocol.PairCompleteResponse{}, protocol.E(protocol.CodeInternal, "device token could not be generated")
	}
	tokenHash := hashSecret(token)
	now := h.nowMS()
	var out protocol.DeviceView
	err = h.st.Write(ctx, func(q *store.Queries) error {
		name, platform, ok, err := q.ConsumePairing(ctx, hashSecret(in.Code), now)
		if err != nil {
			return err
		}
		if !ok {
			return protocol.E(protocol.CodeUnauthenticated, "pairing code is invalid, expired or already used")
		}
		if in.Name != "" {
			name = in.Name
		}
		if in.Platform != "" {
			platform = in.Platform
		}
		if name == "" {
			name = "paired-device"
		}
		if platform == "" {
			platform = "unknown"
		}
		d := store.Device{
			ID: deviceID, Name: name, Platform: platform, TokenHash: tokenHash, LastSeenAt: 0,
		}
		if err := q.InsertDevice(ctx, d); err != nil {
			return err
		}
		out = deviceView(d)
		return q.AppendEvent(ctx, &store.Event{
			Kind: "device.paired", EntityRef: deviceID, EntityRev: 1,
			ProjectionJSON: string(marshalRaw(map[string]any{
				"device_id": deviceID, "name": name, "platform": platform,
			})), At: now,
		})
	})
	if err != nil {
		return protocol.PairCompleteResponse{}, err
	}
	h.notify.Broadcast()
	return protocol.PairCompleteResponse{V: protocol.Version, Device: out, Token: token}, nil
}

// AuthenticateDevice resolves a bearer token to an active device. Unknown,
// revoked and malformed tokens are indistinguishable to the caller.
func (h *Hub) AuthenticateDevice(ctx context.Context, token string) (protocol.DeviceView, error) {
	if token == "" || len(token) > 512 {
		return protocol.DeviceView{}, protocol.E(protocol.CodeUnauthenticated, "a valid device token is required")
	}
	hash := hashSecret(token)
	var d store.Device
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		d, e = q.GetDeviceByTokenHash(ctx, hash)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return protocol.DeviceView{}, protocol.E(protocol.CodeUnauthenticated, "a valid device token is required")
	}
	if err != nil {
		return protocol.DeviceView{}, protocol.E(protocol.CodeUnavailable, "device state unavailable")
	}
	if d.RevokedAt != 0 {
		return protocol.DeviceView{}, protocol.E(protocol.CodeUnauthenticated, "a valid device token is required")
	}
	now := h.nowMS()
	if now-d.LastSeenAt >= 15_000 {
		_ = h.st.Write(ctx, func(q *store.Queries) error {
			return q.TouchDevice(ctx, d.ID, now)
		})
		d.LastSeenAt = now
	}
	return deviceView(d), nil
}

// DeviceActive reports whether a device is known and not revoked. The API uses
// it to notice revocations issued by a separate local admin process.
func (h *Hub) DeviceActive(ctx context.Context, id string) (bool, error) {
	var d store.Device
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		d, e = q.GetDevice(ctx, id)
		return e
	})
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return d.RevokedAt == 0, nil
}

func (h *Hub) ListDevices(ctx context.Context) ([]protocol.DeviceView, error) {
	var devices []store.Device
	err := h.st.Read(ctx, func(q *store.Queries) error {
		var e error
		devices, e = q.ListDevices(ctx)
		return e
	})
	if err != nil {
		return nil, protocol.E(protocol.CodeUnavailable, "device list unavailable")
	}
	out := make([]protocol.DeviceView, 0, len(devices))
	for _, d := range devices {
		out = append(out, deviceView(d))
	}
	return out, nil
}

// RevokeDevice permanently disables one device. The in-process hook is called
// after the transaction commits so the API can close that device's live
// WebSocket connections immediately.
func (h *Hub) RevokeDevice(ctx context.Context, id string) (protocol.DeviceView, error) {
	if !protocol.IsSafeRef(id, 128) {
		return protocol.DeviceView{}, protocol.E(protocol.CodeInvalidArgument, "device_id is required")
	}
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	now := h.nowMS()
	var d store.Device
	err := h.st.Write(ctx, func(q *store.Queries) error {
		changed, e := q.RevokeDevice(ctx, id, now)
		if errors.Is(e, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "device not found")
		}
		if e != nil {
			return e
		}
		d, e = q.GetDevice(ctx, id)
		if e != nil {
			return e
		}
		if changed {
			if e := q.AppendEvent(ctx, &store.Event{
				Kind: "device.revoked", EntityRef: id, EntityRev: 1,
				ProjectionJSON: string(marshalRaw(map[string]any{"device_id": id})), At: now,
			}); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return protocol.DeviceView{}, err
	}
	h.revokeHookMu.Lock()
	hook := h.revokeHook
	h.revokeHookMu.Unlock()
	if hook != nil {
		hook(id)
	}
	h.notify.Broadcast()
	return deviceView(d), nil
}

// DeleteRevokedDevice removes one already-revoked device row. Active devices
// and unknown ids are rejected so deletion can never silently bypass the
// explicit revocation step.
func (h *Hub) DeleteRevokedDevice(ctx context.Context, id string) (DeleteDeviceResult, error) {
	if !protocol.IsSafeRef(id, 128) {
		return DeleteDeviceResult{}, protocol.E(protocol.CodeInvalidArgument, "device_id is required")
	}
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	var out DeleteDeviceResult
	err := h.st.Write(ctx, func(q *store.Queries) error {
		d, e := q.GetDevice(ctx, id)
		if errors.Is(e, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "device not found")
		}
		if e != nil {
			return e
		}
		if d.RevokedAt == 0 {
			return protocol.E("CONFLICT", "active device must be revoked before deletion")
		}
		deleted, e := q.DeleteRevokedDevice(ctx, id)
		if e != nil {
			return e
		}
		if !deleted {
			return protocol.E(protocol.CodeNotFound, "device not found")
		}
		out = DeleteDeviceResult{ID: id, Deleted: true}
		return nil
	})
	if err != nil {
		return DeleteDeviceResult{}, err
	}
	h.notify.Broadcast()
	return out, nil
}

// PruneRevokedDevices removes every revoked device row without touching active
// devices or any mission/message/operation history.
func (h *Hub) PruneRevokedDevices(ctx context.Context) (PruneRevokedDevicesResult, error) {
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	var out PruneRevokedDevicesResult
	err := h.st.Write(ctx, func(q *store.Queries) error {
		deleted, e := q.PruneRevokedDevices(ctx)
		if e != nil {
			return e
		}
		out = PruneRevokedDevicesResult{Deleted: deleted}
		return nil
	})
	if err != nil {
		return PruneRevokedDevicesResult{}, err
	}
	if out.Deleted > 0 {
		h.notify.Broadcast()
	}
	return out, nil
}

// SetDeviceRevokedHandler installs the single API revocation hook. It is
// process-local and never persisted.
func (h *Hub) SetDeviceRevokedHandler(fn func(deviceID string)) {
	h.revokeHookMu.Lock()
	h.revokeHook = fn
	h.revokeHookMu.Unlock()
}

func (h *Hub) UpdateDeviceAPNS(ctx context.Context, id, apnsToken string) (protocol.DeviceView, error) {
	if !protocol.IsSafeRef(id, 128) {
		return protocol.DeviceView{}, protocol.E(protocol.CodeInvalidArgument, "device_id is required")
	}
	if len(apnsToken) > 4096 || (apnsToken != "" && !protocol.IsSafeRef(apnsToken, 4096)) {
		return protocol.DeviceView{}, protocol.E(protocol.CodeInvalidArgument, "apns_token is invalid")
	}
	var d store.Device
	err := h.st.Write(ctx, func(q *store.Queries) error {
		if e := q.UpdateDeviceAPNS(ctx, id, apnsToken); e != nil {
			if errors.Is(e, store.ErrNotFound) {
				return protocol.E(protocol.CodeNotFound, "device not found")
			}
			return e
		}
		var e error
		d, e = q.GetDevice(ctx, id)
		return e
	})
	if err != nil {
		return protocol.DeviceView{}, err
	}
	return deviceView(d), nil
}

// CleanupExpiredPairings is a best-effort housekeeping helper for the server
// loop. It never touches devices.
func (h *Hub) CleanupExpiredPairings(ctx context.Context) error {
	return h.st.Write(ctx, func(q *store.Queries) error {
		return q.DeleteExpiredPairings(ctx, h.nowMS())
	})
}
