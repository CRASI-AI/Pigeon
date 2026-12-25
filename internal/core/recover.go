package core

import "context"

type RecoveryResult struct {
	ExpiredGates       int `json:"expired_gates"`
	ExpiredLeases      int `json:"expired_leases"`
	TempObjectsRemoved int `json:"temp_objects_removed"`
}

// Recover is the startup crash scan. It closes expired gates and leases in
// SQLite (recording events), removes leftover .tmp-* object publications, and
// wakes waiters. It never revives tokens or stopped state.
func (h *Hub) Recover(ctx context.Context) (RecoveryResult, error) {
	rep, err := h.st.Recover(ctx, h.nowMS())
	if err != nil {
		return RecoveryResult{}, err
	}
	removed, err := h.cleanupTempObjects()
	if err != nil {
		return RecoveryResult{}, err
	}
	h.notify.Broadcast()
	return RecoveryResult{
		ExpiredGates: rep.ExpiredGates, ExpiredLeases: rep.ExpiredLeases,
		TempObjectsRemoved: removed,
	}, nil
}
