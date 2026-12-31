package protocol

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

const (
	reportDoneFixturePath   = "../../testdata/contracts/report_done_fixtures.json"
	reportDoneFixtureSchema = "pigeon.report_done.contract_fixtures.v1"
)

type reportDoneFixtureFile struct {
	Schema              string              `json:"schema"`
	MaxImages           int64               `json:"max_images"`
	MaxImageBytes       int64               `json:"max_image_bytes"`
	MaxCommandTextBytes int64               `json:"max_command_text_bytes"`
	MaxProposalCount    int64               `json:"max_proposal_count"`
	NewFormat           []reportDoneFixture `json:"new_format"`
	LegacyFormat        []reportDoneFixture `json:"legacy_format"`
}

type reportDoneFixture struct {
	ID     string                `json:"id"`
	Body   json.RawMessage       `json:"body"`
	Expect reportDoneExpectation `json:"expect"`
}

type reportDoneExpectation struct {
	IsFailure         bool   `json:"is_failure"`
	IsExternalSync    bool   `json:"is_external_sync"`
	IsTruncated       bool   `json:"is_truncated"`
	PushOutcomeStatus string `json:"push_outcome_status"`
}

func loadReportDoneFixtures(t *testing.T) reportDoneFixtureFile {
	t.Helper()
	data, err := os.ReadFile(reportDoneFixturePath)
	if err != nil {
		t.Fatalf("read shared report.done fixture %s: %v", reportDoneFixturePath, err)
	}
	var fixtures reportDoneFixtureFile
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatalf("decode shared report.done fixture: %v", err)
	}
	return fixtures
}

// reportDoneLegacyRawExternal reports the legacy external-sync markers that
// the push classifier recognizes when a row carries no structured origin.
func reportDoneLegacyRawExternal(raw map[string]json.RawMessage, decoded ReportDone) bool {
	var externalFlag bool
	if value, ok := raw["external_sync"]; ok && json.Unmarshal(value, &externalFlag) == nil && externalFlag {
		return true
	}
	for _, key := range []string{"external_sync", "status", "kind"} {
		if strings.EqualFold(strings.TrimSpace(reportDoneRawString(raw[key])), "external_sync") {
			return true
		}
	}
	return strings.Contains(decoded.Outcome, "【外部会话同步】") ||
		strings.Contains(strings.ToLower(decoded.Outcome), "external_sync")
}

func reportDoneRawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func TestReportDoneContractFixtureConstantsAndIDs(t *testing.T) {
	fixtures := loadReportDoneFixtures(t)
	if fixtures.Schema != reportDoneFixtureSchema {
		t.Fatalf("fixture schema = %q, want %q", fixtures.Schema, reportDoneFixtureSchema)
	}
	// Frozen boundary constants shared with the Swift report-done contract.
	if fixtures.MaxImages != 4 {
		t.Errorf("max_images = %d, want 4", fixtures.MaxImages)
	}
	if fixtures.MaxImageBytes != 10485760 {
		t.Errorf("max_image_bytes = %d, want 10485760", fixtures.MaxImageBytes)
	}
	if fixtures.MaxCommandTextBytes != 32768 {
		t.Errorf("max_command_text_bytes = %d, want 32768", fixtures.MaxCommandTextBytes)
	}
	if fixtures.MaxProposalCount != 3 {
		t.Errorf("max_proposal_count = %d, want 3", fixtures.MaxProposalCount)
	}

	wantNew := map[string]bool{
		"local_dispatch_done":          false,
		"local_dispatch_failed":        false,
		"external_sync_done_truncated": false,
		"recovery_interrupted":         false,
		"mcp_report_done":              false,
		"admin_report_done":            false,
	}
	wantLegacy := map[string]bool{
		"legacy_done":          false,
		"legacy_failed":        false,
		"legacy_external_sync": false,
	}
	seen := map[string]bool{}
	for _, f := range fixtures.NewFormat {
		if _, ok := wantNew[f.ID]; !ok {
			t.Errorf("unexpected new_format fixture id %q", f.ID)
			continue
		}
		if seen[f.ID] {
			t.Errorf("duplicate fixture id %q", f.ID)
		}
		seen[f.ID] = true
	}
	for _, f := range fixtures.LegacyFormat {
		if _, ok := wantLegacy[f.ID]; !ok {
			t.Errorf("unexpected legacy_format fixture id %q", f.ID)
			continue
		}
		if seen[f.ID] {
			t.Errorf("duplicate fixture id %q", f.ID)
		}
		seen[f.ID] = true
	}
	for id := range wantNew {
		if !seen[id] {
			t.Errorf("missing new_format fixture id %q", id)
		}
	}
	for id := range wantLegacy {
		if !seen[id] {
			t.Errorf("missing legacy_format fixture id %q", id)
		}
	}
	if len(fixtures.NewFormat) != len(wantNew) || len(fixtures.LegacyFormat) != len(wantLegacy) {
		t.Errorf("fixture counts new=%d legacy=%d, want %d and %d",
			len(fixtures.NewFormat), len(fixtures.LegacyFormat), len(wantNew), len(wantLegacy))
	}
}

func TestReportDoneContractFixturesDecodeRoundTripAndLegacyOmission(t *testing.T) {
	fixtures := loadReportDoneFixtures(t)
	check := func(f reportDoneFixture, legacy bool) {
		t.Helper()
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(f.Body, &raw); err != nil {
			t.Fatalf("%s: decode raw body: %v", f.ID, err)
		}

		var decoded ReportDone
		if e := StrictDecode(f.Body, &decoded); e != nil {
			t.Fatalf("%s: StrictDecode: %v", f.ID, e)
		}
		if decoded.Kind != reportDoneRawString(raw["kind"]) {
			t.Errorf("%s: kind = %q", f.ID, decoded.Kind)
		}
		if decoded.Outcome != reportDoneRawString(raw["outcome"]) {
			t.Errorf("%s: outcome = %q", f.ID, decoded.Outcome)
		}
		var rawArtifacts []string
		if err := json.Unmarshal(raw["artifact_ids"], &rawArtifacts); err != nil {
			t.Fatalf("%s: decode artifact_ids: %v", f.ID, err)
		}
		if !reflect.DeepEqual(decoded.ArtifactIDs, rawArtifacts) {
			t.Errorf("%s: artifact_ids = %v, want %v", f.ID, decoded.ArtifactIDs, rawArtifacts)
		}

		rawStatus, hasStatus := raw["outcome_status"]
		if decoded.OutcomeStatus != reportDoneRawString(rawStatus) {
			t.Errorf("%s: outcome_status = %q, want %q", f.ID, decoded.OutcomeStatus, reportDoneRawString(rawStatus))
		}
		rawOrigin, hasOrigin := raw["origin"]
		if decoded.Origin != reportDoneRawString(rawOrigin) {
			t.Errorf("%s: origin = %q, want %q", f.ID, decoded.Origin, reportDoneRawString(rawOrigin))
		}
		_, hasTruncated := raw["truncated"]
		if decoded.Truncated != f.Expect.IsTruncated {
			t.Errorf("%s: truncated = %v, want %v", f.ID, decoded.Truncated, f.Expect.IsTruncated)
		}
		if hasTruncated != f.Expect.IsTruncated {
			t.Errorf("%s: fixture has truncated key = %v, want %v", f.ID, hasTruncated, f.Expect.IsTruncated)
		}

		if legacy {
			if hasStatus || hasOrigin || hasTruncated {
				t.Errorf("%s: legacy fixture unexpectedly carries Wave 7e keys: status=%v origin=%v truncated=%v",
					f.ID, hasStatus, hasOrigin, hasTruncated)
			}
		} else {
			if !hasStatus || !hasOrigin {
				t.Errorf("%s: new fixture must carry outcome_status and origin: status=%v origin=%v",
					f.ID, hasStatus, hasOrigin)
			}
		}

		// Decode -> encode must reproduce the shared fixture byte-for-byte at
		// the canonical JSON level, including omission of false/empty fields.
		encoded, err := json.Marshal(decoded)
		if err != nil {
			t.Fatalf("%s: marshal roundtrip: %v", f.ID, err)
		}
		wantCanon, e := CanonicalJSON(f.Body)
		if e != nil {
			t.Fatalf("%s: canonical fixture body: %v", f.ID, e)
		}
		gotCanon, e := CanonicalJSON(encoded)
		if e != nil {
			t.Fatalf("%s: canonical roundtrip body: %v", f.ID, e)
		}
		if !bytes.Equal(wantCanon, gotCanon) {
			t.Errorf("%s: roundtrip body = %s, want %s", f.ID, gotCanon, wantCanon)
		}
		var roundTrip map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &roundTrip); err != nil {
			t.Fatalf("%s: decode roundtrip map: %v", f.ID, err)
		}
		_, rtHasStatus := roundTrip["outcome_status"]
		_, rtHasOrigin := roundTrip["origin"]
		_, rtHasTruncated := roundTrip["truncated"]
		if rtHasStatus != hasStatus || rtHasOrigin != hasOrigin || rtHasTruncated != hasTruncated {
			t.Errorf("%s: roundtrip optional keys status=%v origin=%v truncated=%v, want %v/%v/%v",
				f.ID, rtHasStatus, rtHasOrigin, rtHasTruncated, hasStatus, hasOrigin, hasTruncated)
		}

		// Cross-language expectation sanity: the fixture's derived booleans
		// must agree with the fields stored in the body.
		gotExternal := decoded.Origin == "external_sync" ||
			(decoded.Origin == "" && reportDoneLegacyRawExternal(raw, decoded))
		if gotExternal != f.Expect.IsExternalSync {
			t.Errorf("%s: derived external sync = %v, want %v", f.ID, gotExternal, f.Expect.IsExternalSync)
		}
		gotFailure := decoded.OutcomeStatus == "failed" || decoded.OutcomeStatus == "interrupted" ||
			(decoded.OutcomeStatus == "" && strings.HasPrefix(strings.TrimSpace(decoded.Outcome), "执行失败"))
		if gotFailure != f.Expect.IsFailure {
			t.Errorf("%s: derived failure = %v, want %v", f.ID, gotFailure, f.Expect.IsFailure)
		}
		if f.Expect.PushOutcomeStatus != "done" && f.Expect.PushOutcomeStatus != "failed" &&
			f.Expect.PushOutcomeStatus != "external_sync" {
			t.Errorf("%s: unknown push_outcome_status %q", f.ID, f.Expect.PushOutcomeStatus)
		}
	}

	for _, f := range fixtures.NewFormat {
		f := f
		t.Run("new/"+f.ID, func(t *testing.T) { check(f, false) })
	}
	for _, f := range fixtures.LegacyFormat {
		f := f
		t.Run("legacy/"+f.ID, func(t *testing.T) { check(f, true) })
	}
}

func TestReportDoneOptionalFieldsOmitEmptyOnLegacyEncode(t *testing.T) {
	legacy := ReportDone{Kind: "done", Outcome: "旧版完成", ArtifactIDs: []string{"art_legacy"}}
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy ReportDone: %v", err)
	}
	want := `{"kind":"done","outcome":"旧版完成","artifact_ids":["art_legacy"]}`
	if string(encoded) != want {
		t.Fatalf("legacy ReportDone encoded = %s, want %s", encoded, want)
	}

	structured := ReportDone{
		Kind: "done", Outcome: "新版完成", ArtifactIDs: []string{},
		OutcomeStatus: "done", Origin: "local_dispatch", Truncated: true,
	}
	encoded, err = json.Marshal(structured)
	if err != nil {
		t.Fatalf("marshal structured ReportDone: %v", err)
	}
	want = `{"kind":"done","outcome":"新版完成","artifact_ids":[],"outcome_status":"done","origin":"local_dispatch","truncated":true}`
	if string(encoded) != want {
		t.Fatalf("structured ReportDone encoded = %s, want %s", encoded, want)
	}

	withoutTruncation := structured
	withoutTruncation.Truncated = false
	encoded, err = json.Marshal(withoutTruncation)
	if err != nil {
		t.Fatalf("marshal non-truncated ReportDone: %v", err)
	}
	if strings.Contains(string(encoded), `"truncated"`) {
		t.Fatalf("truncated=false must be omitted: %s", encoded)
	}
}

func TestReportDoneStructuredFieldsDecodeThroughMCPReport(t *testing.T) {
	fixtures := loadReportDoneFixtures(t)
	bodies := map[string]json.RawMessage{}
	for _, f := range fixtures.NewFormat {
		bodies[f.ID] = f.Body
	}
	for _, f := range fixtures.LegacyFormat {
		bodies[f.ID] = f.Body
	}
	// Stored external-sync rows carry a newline header and are written by the
	// observer, not parsed from MCP input. The remaining fixture bodies are
	// valid MCP report(done) arguments.
	for _, id := range []string{"local_dispatch_done", "local_dispatch_failed", "mcp_report_done", "admin_report_done", "legacy_done", "legacy_failed"} {
		body, ok := bodies[id]
		if !ok {
			t.Fatalf("fixture body %q missing", id)
		}
		req, pe := DecodeRequest(ToolReport, []byte(validEnvelope(string(body))))
		if pe != nil {
			t.Fatalf("%s: DecodeRequest: %v", id, pe)
		}
		parsed, ok := req.Body.(*ReportDone)
		if !ok {
			t.Fatalf("%s: decoded body type = %T, want *ReportDone", id, req.Body)
		}
		var want ReportDone
		if err := json.Unmarshal(body, &want); err != nil {
			t.Fatalf("%s: decode fixture body: %v", id, err)
		}
		if !reflect.DeepEqual(*parsed, want) {
			t.Errorf("%s: DecodeRequest body = %+v, want %+v", id, *parsed, want)
		}
	}

	// A client may already send the optional fields; the parser accepts them
	// and preserves the decoded values for the producer to normalize.
	clientBody := `{"kind":"done","outcome":"client supplied","artifact_ids":[],"outcome_status":"failed","origin":"local_dispatch","truncated":true}`
	req, pe := DecodeRequest(ToolReport, []byte(validEnvelope(clientBody)))
	if pe != nil {
		t.Fatalf("DecodeRequest with structured fields: %v", pe)
	}
	parsed, ok := req.Body.(*ReportDone)
	if !ok || parsed.OutcomeStatus != "failed" || parsed.Origin != "local_dispatch" || !parsed.Truncated {
		t.Fatalf("structured client body = %#v", req.Body)
	}
}

func TestRunDoneReportCarriesStructuredTruncatedFlag(t *testing.T) {
	report := RunDoneReport{
		MissionID: "mis_1", RunID: "run_1", AuthorID: "executor", Summary: "done",
		ArtifactIDs: []string{"art_1"}, Truncated: true,
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal RunDoneReport: %v", err)
	}
	if !strings.Contains(string(encoded), `"truncated":true`) {
		t.Fatalf("RunDoneReport omitted truncated flag: %s", encoded)
	}
	var decoded RunDoneReport
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode RunDoneReport: %v", err)
	}
	if !decoded.Truncated || decoded.Summary != "done" || len(decoded.ArtifactIDs) != 1 {
		t.Fatalf("RunDoneReport roundtrip = %+v", decoded)
	}

	report.Truncated = false
	encoded, err = json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal non-truncated RunDoneReport: %v", err)
	}
	if strings.Contains(string(encoded), `"truncated"`) {
		t.Fatalf("RunDoneReport truncated=false must be omitted: %s", encoded)
	}
}
