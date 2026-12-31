package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pigeon/internal/apns"
	"pigeon/internal/core"
	"pigeon/internal/protocol"
)

// dispatchAPNSPushEvent is the composition-layer bridge from the core's
// neutral event summaries to APNs. It asks the hub for a narrow read-only
// metadata summary; only when previewMode is summary does it request the
// optional bounded preview candidate, which internal/apns force-sanitizes
// before any display field can enter the payload.
func dispatchAPNSPushEvent(hub *core.Hub, client *apns.Client, logger *log.Logger, ev protocol.EventView, previewMode string) {
	if client == nil {
		return
	}
	switch ev.Kind {
	case "gate.created", "control.stopped", "report.ready", "report.done":
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	meta := hub.PushEventMetadataWithPreview(ctx, ev, previewMode == "summary")
	gateID := ""
	if ev.Kind == "gate.created" {
		gateID = ev.EntityRef
	}
	devices, err := hub.ListDevices(ctx)
	if err != nil {
		logger.Printf("apns device lookup failed")
		return
	}
	n := apns.Notification{
		Kind: ev.Kind, MissionID: ev.MissionID, MissionTitle: meta.MissionTitle,
		WorkspaceKey: meta.WorkspaceKey, GateID: gateID, GateKind: meta.GateKind,
		RoleName: meta.RoleName, TargetRoleName: meta.TargetRoleName,
		OutcomeStatus: meta.OutcomeStatus, ArtifactCount: meta.ArtifactCount,
		EventSeq: ev.Seq, Preview: meta.Preview,
	}
	for _, device := range devices {
		if !device.Active || device.APNSToken == "" {
			continue
		}
		client.Enqueue(device.ID, device.APNSToken, n)
	}
}

// resolveAPNSPreviewMode picks the APNs lock-screen preview mode. An explicit
// --apns-preview value wins and must be none or summary; otherwise the optional
// private <data-dir>/apns-preview.mode file is read once at startup and only
// summary enables the sanitized preview. Missing or unrecognized file values
// fall back to none, preserving the zero-body baseline by default.
func resolveAPNSPreviewMode(explicit, dataDir string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(explicit))
	if value != "" {
		switch value {
		case "none", "summary":
			return value, nil
		default:
			return "", fmt.Errorf("--apns-preview must be none or summary, got %q", explicit)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "apns-preview.mode"))
	if err != nil {
		return "none", nil
	}
	if strings.ToLower(strings.TrimSpace(string(raw))) == "summary" {
		return "summary", nil
	}
	return "none", nil
}
