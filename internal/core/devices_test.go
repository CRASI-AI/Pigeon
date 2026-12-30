package core

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"pigeon/internal/protocol"
	"pigeon/internal/store"
)

func TestDeleteRevokedDeviceRejectsActiveMissingAndInvalid(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	active, _ := pairTestDevice(t, e, "active mac", "macos")

	if _, err := e.h.DeleteRevokedDevice(ctx, active.ID); err == nil {
		t.Fatal("active device deletion unexpectedly succeeded")
	} else {
		requireProtocolCode(t, err, "CONFLICT")
		var pe *protocol.Error
		if !asProtocolError(err, &pe) || pe.Message != "active device must be revoked before deletion" {
			t.Fatalf("conflict error = %v", err)
		}
	}
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		d, err := q.GetDevice(ctx, active.ID)
		if err != nil {
			return err
		}
		if d.RevokedAt != 0 || d.Name != active.Name {
			t.Fatalf("active device changed after rejected deletion: %+v", d)
		}
		return nil
	}); err != nil {
		t.Fatalf("active device missing after rejected deletion: %v", err)
	}

	if _, err := e.h.DeleteRevokedDevice(ctx, "dev_missing"); err == nil {
		t.Fatal("missing device deletion unexpectedly succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}
	if _, err := e.h.DeleteRevokedDevice(ctx, ""); err == nil {
		t.Fatal("invalid device id was accepted")
	} else {
		requireProtocolCode(t, err, protocol.CodeInvalidArgument)
	}
}

func TestDeleteRevokedDeviceRemovesOnlyRevokedRow(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	active, _ := pairTestDevice(t, e, "active mac", "macos")
	revoked, _ := pairTestDevice(t, e, "old phone", "ios")
	if _, err := e.h.RevokeDevice(ctx, revoked.ID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}

	result, err := e.h.DeleteRevokedDevice(ctx, revoked.ID)
	if err != nil {
		t.Fatalf("DeleteRevokedDevice: %v", err)
	}
	if result.ID != revoked.ID || !result.Deleted {
		t.Fatalf("delete result = %+v", result)
	}
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		_, err := q.GetDevice(ctx, revoked.ID)
		return err
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted device lookup error = %v, want ErrNotFound", err)
	}
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		d, err := q.GetDevice(ctx, active.ID)
		if err != nil {
			return err
		}
		if d.RevokedAt != 0 {
			t.Fatalf("active device was altered: %+v", d)
		}
		return nil
	}); err != nil {
		t.Fatalf("active device lost after single delete: %v", err)
	}
	if _, err := e.h.DeleteRevokedDevice(ctx, revoked.ID); err == nil {
		t.Fatal("second deletion of the same device unexpectedly succeeded")
	} else {
		requireProtocolCode(t, err, protocol.CodeNotFound)
	}
}

func TestPruneRevokedDevicesKeepsActiveDevicesAndHistory(t *testing.T) {
	e := newTestEnv(t, nil, nil)
	ctx := context.Background()
	activeIDs := make([]string, 0, 2)
	for _, name := range []string{"active mac", "active ipad"} {
		dev, _ := pairTestDevice(t, e, name, "macos")
		activeIDs = append(activeIDs, dev.ID)
	}
	revokedIDs := make([]string, 0, 2)
	for _, name := range []string{"revoked phone", "revoked old mac"} {
		dev, _ := pairTestDevice(t, e, name, "ios")
		if _, err := e.h.RevokeDevice(ctx, dev.ID); err != nil {
			t.Fatalf("RevokeDevice(%s): %v", name, err)
		}
		revokedIDs = append(revokedIDs, dev.ID)
	}

	r := e.call(protocol.ToolReport, map[string]any{
		"kind": "progress", "phase": "work", "text": "history must survive device cleanup",
	})
	if r.Status != protocol.StatusOK {
		t.Fatalf("report history seed: status=%q error=%+v result=%s", r.Status, r.Error, r.Result)
	}

	var messagesBefore []store.Message
	var operationsBefore []store.Operation
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		var err error
		if messagesBefore, err = q.ListMessagesByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		operationsBefore, err = q.ListOperationsByRun(ctx, e.run.ID)
		return err
	}); err != nil {
		t.Fatalf("read history before prune: %v", err)
	}
	if len(messagesBefore) == 0 || len(operationsBefore) == 0 {
		t.Fatalf("history seed missing: messages=%d operations=%d", len(messagesBefore), len(operationsBefore))
	}

	result, err := e.h.PruneRevokedDevices(ctx)
	if err != nil {
		t.Fatalf("PruneRevokedDevices: %v", err)
	}
	if result.Deleted != int64(len(revokedIDs)) {
		t.Fatalf("prune deleted = %d, want %d", result.Deleted, len(revokedIDs))
	}
	devices, err := e.h.ListDevices(ctx)
	if err != nil {
		t.Fatalf("ListDevices after prune: %v", err)
	}
	if len(devices) != len(activeIDs) {
		t.Fatalf("remaining devices = %+v, want only %v", devices, activeIDs)
	}
	wantActive := make(map[string]bool, len(activeIDs))
	for _, id := range activeIDs {
		wantActive[id] = true
	}
	for _, device := range devices {
		if !device.Active || !wantActive[device.ID] {
			t.Fatalf("remaining device = %+v, want one of active %v", device, activeIDs)
		}
	}
	if err := e.st.Read(ctx, func(q *store.Queries) error {
		for _, id := range revokedIDs {
			if _, err := q.GetDevice(ctx, id); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("revoked device %s lookup error = %v, want ErrNotFound", id, err)
			}
		}
		var err error
		var messagesAfter []store.Message
		var operationsAfter []store.Operation
		if messagesAfter, err = q.ListMessagesByMission(ctx, e.mission.ID); err != nil {
			return err
		}
		if operationsAfter, err = q.ListOperationsByRun(ctx, e.run.ID); err != nil {
			return err
		}
		if !reflect.DeepEqual(messagesAfter, messagesBefore) {
			t.Fatal("prune changed mission message history")
		}
		if !reflect.DeepEqual(operationsAfter, operationsBefore) {
			t.Fatal("prune changed operation history")
		}
		return nil
	}); err != nil {
		t.Fatalf("verify prune history: %v", err)
	}

	again, err := e.h.PruneRevokedDevices(ctx)
	if err != nil {
		t.Fatalf("second PruneRevokedDevices: %v", err)
	}
	if again.Deleted != 0 {
		t.Fatalf("second prune deleted = %d, want 0", again.Deleted)
	}
}
