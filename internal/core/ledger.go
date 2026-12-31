package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

var ledgerKinds = map[string]bool{
	"goal": true, "redline": true, "decision": true, "fact": true,
	"open_question": true, "acceptance": true, "evidence": true,
}

type LedgerInput struct {
	MissionID   string          `json:"mission_id"`
	Kind        string          `json:"kind"`
	ItemKey     string          `json:"item_key"`
	Body        json.RawMessage `json:"body"`
	SourceRef   string          `json:"source_ref"`
	Authority   string          `json:"authority"`
	SupersedesN int64           `json:"supersedes_n,omitempty"`
	ActorID     string          `json:"actor_id"`
}

type LedgerEntryView struct {
	MissionID   string          `json:"mission_id"`
	N           int64           `json:"n"`
	Kind        string          `json:"kind"`
	ItemKey     string          `json:"item_key"`
	Body        json.RawMessage `json:"body"`
	SourceRef   string          `json:"source_ref"`
	Authority   string          `json:"authority"`
	SupersedesN int64           `json:"supersedes_n,omitempty"`
	ActorID     string          `json:"actor_id"`
	CreatedAt   string          `json:"created_at"`
}

func ledgerEntryView(e store.LedgerEntry) LedgerEntryView {
	return LedgerEntryView{
		MissionID: e.MissionID, N: e.N, Kind: e.Kind, ItemKey: e.ItemKey,
		Body: json.RawMessage(e.BodyJSON), SourceRef: e.SourceRef, Authority: e.Authority,
		SupersedesN: e.SupersedesN, ActorID: e.ActorID, CreatedAt: nowRFC(e.CreatedAt),
	}
}

// AppendLedgerEntry is an append-only revision. A revision may supersede one
// prior entry for the same item_key; the old row is never overwritten.
func (h *Hub) AppendLedgerEntry(ctx context.Context, in LedgerInput) (LedgerEntryView, error) {
	if !protocol.IsSafeRef(in.MissionID, 128) || !ledgerKinds[in.Kind] || !protocol.IsSafeRef(in.ItemKey, 256) {
		return LedgerEntryView{}, protocol.E(protocol.CodeInvalidArgument, "valid mission_id, ledger kind, and item_key are required")
	}
	if in.SourceRef == "" {
		in.SourceRef = "local:admin"
	}
	if in.Authority == "" {
		in.Authority = "local-human"
	}
	if in.ActorID == "" {
		in.ActorID = "local-admin"
	}
	if !protocol.IsSafeRef(in.SourceRef, 256) || !protocol.IsSafeRef(in.Authority, 256) || !protocol.IsSafeRef(in.ActorID, 128) {
		return LedgerEntryView{}, protocol.E(protocol.CodeInvalidArgument, "ledger metadata is invalid")
	}
	if len(in.Body) == 0 {
		in.Body = json.RawMessage(`{}`)
	}
	v, pe := protocol.ParseStrictJSON(in.Body)
	if pe != nil {
		return LedgerEntryView{}, pe
	}
	if _, ok := v.(map[string]any); !ok {
		return LedgerEntryView{}, protocol.E(protocol.CodeInvalidArgument, "ledger body must be a JSON object")
	}
	canon, pe := protocol.CanonicalJSON(in.Body)
	if pe != nil {
		return LedgerEntryView{}, pe
	}
	in.Body = canon

	var out store.LedgerEntry
	err := h.st.Write(ctx, func(q *store.Queries) error {
		ctrl, err := q.GetControl(ctx)
		if err != nil {
			return protocol.E(protocol.CodeUnavailable, "control state unavailable")
		}
		if ctrl.Stopped {
			return protocol.E(protocol.CodeStopped, "hub is stopped")
		}
		m, err := q.GetMission(ctx, in.MissionID)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.E(protocol.CodeNotFound, "mission not found")
		}
		if err != nil {
			return err
		}
		if in.SupersedesN > 0 {
			old, err := q.GetLedgerEntry(ctx, in.MissionID, in.SupersedesN)
			if errors.Is(err, store.ErrNotFound) {
				return protocol.E(protocol.CodeNotFound, "superseded ledger entry not found")
			}
			if err != nil {
				return err
			}
			if old.ItemKey != in.ItemKey {
				return protocol.E(protocol.CodeInvalidArgument, "a revision can only supersede the same item_key")
			}
		}
		now := h.nowMS()
		out = store.LedgerEntry{
			MissionID: in.MissionID, N: m.LedgerRev + 1, Kind: in.Kind, ItemKey: in.ItemKey,
			BodyJSON: string(in.Body), SourceRef: in.SourceRef, Authority: in.Authority,
			SupersedesN: in.SupersedesN, ActorID: in.ActorID, CreatedAt: now,
		}
		if err := q.InsertLedgerEntry(ctx, out); err != nil {
			return err
		}
		m.LedgerRev = out.N
		m.Rev++
		m.UpdatedAt = now
		if err := q.SaveMission(ctx, m); err != nil {
			return err
		}
		return q.AppendEvent(ctx, &store.Event{
			MissionID: m.ID, Kind: "ledger.appended", EntityRef: fmt.Sprintf("ledger:%d", out.N),
			EntityRev: out.N, ProjectionJSON: string(marshalRaw(map[string]any{
				"n": out.N, "kind": out.Kind, "item_key": out.ItemKey, "supersedes_n": out.SupersedesN,
				"mission_rev": m.Rev,
			})), At: now,
		})
	})
	if err != nil {
		return LedgerEntryView{}, err
	}
	return ledgerEntryView(out), nil
}

func (h *Hub) ListLedger(ctx context.Context, missionID string) ([]LedgerEntryView, error) {
	if !protocol.IsSafeRef(missionID, 128) {
		return nil, protocol.E(protocol.CodeInvalidArgument, "mission_id is required")
	}
	var out []LedgerEntryView
	err := h.st.Read(ctx, func(q *store.Queries) error {
		entries, err := q.ListLedgerEntries(ctx, missionID)
		if err != nil {
			return err
		}
		for _, e := range entries {
			out = append(out, ledgerEntryView(e))
		}
		return nil
	})
	if err != nil {
		return nil, protocol.E(protocol.CodeUnavailable, "ledger unavailable")
	}
	return out, nil
}
