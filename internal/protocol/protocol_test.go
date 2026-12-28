package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCanonicalJSONRFC8785Subset(t *testing.T) {
	in := []byte(`{"z":1,"a":1e2,"m":-0,"s":"<&>\u00e9","arr":[3,2,1],"f":1e20,"g":1e21,"h":1e-7,"i":1e-6}`)
	got, e := CanonicalJSON(in)
	if e != nil {
		t.Fatalf("CanonicalJSON: %v", e)
	}
	want := `{"a":100,"arr":[3,2,1],"f":100000000000000000000,"g":1e+21,"h":1e-7,"i":0.000001,"m":0,"s":"<&>é","z":1}`
	if string(got) != want {
		t.Fatalf("canonical JSON mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestCanonicalJSONRejectsDuplicateAtAnyDepth(t *testing.T) {
	cases := []string{
		`{"a":1,"a":2}`,
		`{"body":{"x":1,"x":2}}`,
		`[{"kind":"progress","kind":"done"}]`,
	}
	for _, in := range cases {
		_, e := CanonicalJSON([]byte(in))
		if e == nil || e.Code != CodeDuplicateKey {
			t.Errorf("duplicate input %s: got %v, want DUPLICATE_KEY", in, e)
		}
	}
	if _, e := ParseStrictJSON([]byte(`{"a":1} trailing`)); e == nil || e.Code != CodeInvalidJSON {
		t.Errorf("trailing data not rejected: %v", e)
	}
}

func TestJSONCanonicalizationIsInvariantAndStable(t *testing.T) {
	a := []byte(`{ "b": 2, "a": {"y": true, "x": "é"} }`)
	b := []byte(`{"a":{"x":"é","y":true},"b":2}`)
	ca, e := CanonicalJSON(a)
	if e != nil {
		t.Fatal(e)
	}
	cb, e := CanonicalJSON(b)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(ca, cb) {
		t.Fatalf("canonical bytes differ: %s != %s", ca, cb)
	}
	// Request hash must not depend on map insertion order or JSON whitespace.
	h1, e1 := RequestHash(ToolReport, mustStrict(t, a))
	h2, e2 := RequestHash(ToolReport, mustStrict(t, b))
	if e1 != nil || e2 != nil || h1 != h2 {
		t.Fatalf("request hashes differ: %q %v / %q %v", h1, e1, h2, e2)
	}
	h3, _ := RequestHash(ToolHandoff, mustStrict(t, a))
	if h3 == h1 {
		t.Fatal("tool name must be covered by request hash")
	}
}

func mustStrict(t *testing.T, b []byte) any {
	t.Helper()
	v, e := ParseStrictJSON(b)
	if e != nil {
		t.Fatalf("ParseStrictJSON: %v", e)
	}
	return v
}

func validEnvelope(toolBody string) string {
	return `{"v":"0.1","msg_id":"m_1","mission_id":"mis_1","run_id":"run_1","session_id":"ses_1",` +
		`"generation":1,"turn_id":"trn_1","caused_by":"op_1","body":` + toolBody + `}`
}

func TestDecodeRequestStrictBodyValidation(t *testing.T) {
	raw := []byte(validEnvelope(`{"kind":"progress","phase":"build","text":"compiled"}`))
	r, e := DecodeRequest(ToolReport, raw)
	if e != nil {
		t.Fatalf("DecodeRequest: %v", e)
	}
	if r.Tool != ToolReport || r.Hash == "" {
		t.Fatalf("request not populated: %+v", r)
	}
	if _, ok := r.Body.(*ReportProgress); !ok {
		t.Fatalf("body type = %T", r.Body)
	}

	// Duplicate JSON keys are rejected before any idempotency table is touched.
	dup := []byte(strings.Replace(validEnvelope(`{"kind":"progress","phase":"p","text":"t"}`), `"phase":"p"`, `"phase":"p","phase":"q"`, 1))
	if _, e := DecodeRequest(ToolReport, dup); e == nil || e.Code != CodeDuplicateKey {
		t.Fatalf("duplicate key: got %v, want DUPLICATE_KEY", e)
	}
	// Unknown body fields are rejected.
	unknown := []byte(validEnvelope(`{"kind":"progress","phase":"p","text":"t","extra":true}`))
	if _, e := DecodeRequest(ToolReport, unknown); e == nil || e.Code != CodeInvalidArgument {
		t.Fatalf("unknown field: got %v", e)
	}
	// A plan asks for a structured proposal reference.
	badPlan := []byte(validEnvelope(`{"kind":"plan","question":"may I?","options":["yes","no"]}`))
	if _, e := DecodeRequest(ToolAskHuman, badPlan); e == nil || e.Code != CodeInvalidArgument {
		t.Fatalf("plan without proposal_ref: got %v", e)
	}
	// wait_ms is capped at the 20s single-wait ceiling.
	longWait := []byte(validEnvelope(`{"kind":"question","question":"q?","wait_ms":20001}`))
	if _, e := DecodeRequest(ToolAskHuman, longWait); e == nil || e.Code != CodeInvalidArgument {
		t.Fatalf("wait_ms cap not enforced: %v", e)
	}
	// Wrong protocol version.
	wrongV := []byte(strings.Replace(validEnvelope(`{"kind":"progress","phase":"p","text":"t"}`), `"v":"0.1"`, `"v":"9.9"`, 1))
	if _, e := DecodeRequest(ToolReport, wrongV); e == nil || e.Code != CodeUnsupported {
		t.Fatalf("version check: %v", e)
	}
}

func TestReceiptJSONRoundTrip(t *testing.T) {
	r := NewReceipt("m_1", "op_1", StatusPending, map[string]any{"gate_id": "g_1", "blocked": true}, 9)
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back Receipt
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.Status != StatusPending || back.ReceiptID != "op_1" || back.EventSeq != 9 || !bytes.Contains(back.Result, []byte(`"gate_id":"g_1"`)) {
		t.Fatalf("round trip changed receipt: %s", b)
	}
	if IsErrorStatus(StatusPending) || !IsErrorStatus(StatusError) || !IsErrorStatus(StatusRejected) {
		t.Fatal("MCP isError mapping is wrong")
	}
}

func TestDecodeAllAskHumanKindsAndReportKinds(t *testing.T) {
	askKinds := []string{"question", "plan", "scope_change", "risk"}
	for _, kind := range askKinds {
		proposal := ""
		if kind != "question" {
			proposal = `"proposal_ref":"proposal-1",`
		}
		body := `{"kind":"` + kind + `","question":"q?","options":["yes","no"],` + proposal + `"wait_ms":0}`
		if _, e := DecodeRequest(ToolAskHuman, []byte(validEnvelope(body))); e != nil {
			t.Errorf("ask_human kind %s rejected: %v", kind, e)
		}
	}
	reportBodies := []string{
		`{"kind":"progress","phase":"p","text":"t"}`,
		`{"kind":"artifact","staged_path":"x","digest":"` + strings.Repeat("a", 64) + `","media_type":"text/plain"}`,
		`{"kind":"ready","pack_digest":"` + strings.Repeat("b", 64) + `","scope_ref":"s","next_ref":"n"}`,
		`{"kind":"done","outcome":"ok","artifact_ids":[]}`,
	}
	for _, body := range reportBodies {
		if _, e := DecodeRequest(ToolReport, []byte(validEnvelope(body))); e != nil {
			t.Errorf("report body %s rejected: %v", body, e)
		}
	}
}

func TestHandoffKeepsWave1ArtifactsAndAcceptsPromptMode(t *testing.T) {
	legacy := []byte(validEnvelope(`{"target_slot":"reviewer","objective_ref":"obj:legacy",` +
		`"artifact_ids":["art_1"],"acceptance_ref":"accept:legacy","session_mode":"new"}`))
	req, e := DecodeRequest(ToolHandoff, legacy)
	if e != nil {
		t.Fatalf("legacy artifact handoff rejected: %v", e)
	}
	if body, ok := req.Body.(*Handoff); !ok || len(body.ArtifactIDs) != 1 || body.Prompt != "" {
		t.Fatalf("legacy handoff body = %#v", req.Body)
	}

	promptMode := []byte(validEnvelope(`{"target_slot":"executor","objective_ref":"obj:prompt",` +
		`"artifact_ids":[],"acceptance_ref":"accept:prompt","session_mode":"resume",` +
		`"prompt":"实施跨角色派发","permission_tier":"workspace","native_ref":"session-abc"}`))
	req, e = DecodeRequest(ToolHandoff, promptMode)
	if e != nil {
		t.Fatalf("prompt handoff rejected: %v", e)
	}
	body, ok := req.Body.(*Handoff)
	if !ok || body.Prompt != "实施跨角色派发" || body.PermissionTier != "workspace" ||
		body.NativeRef != "session-abc" || len(body.ArtifactIDs) != 0 {
		t.Fatalf("prompt handoff body = %#v", req.Body)
	}

	defaulted := []byte(validEnvelope(`{"target_slot":"reviewer","objective_ref":"obj:default",` +
		`"artifact_ids":[],"acceptance_ref":"accept:default","session_mode":"new","prompt":"  do it  "}`))
	if _, e := DecodeRequest(ToolHandoff, defaulted); e != nil {
		t.Fatalf("prompt handoff without explicit permission rejected: %v", e)
	}

	invalid := map[string]string{
		"missing prompt with empty artifacts":    `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"new"}`,
		"whitespace prompt with empty artifacts": `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"new","prompt":"   "}`,
		"prompt too long":                        `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"new","prompt":"` + strings.Repeat("a", MaxHandoffPromptBytes+1) + `"}`,
		"invalid permission":                     `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"new","prompt":"do it","permission_tier":"admin"}`,
		"invalid session mode":                   `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"auto","prompt":"do it"}`,
		"missing objective ref":                  `{"target_slot":"reviewer","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"new","prompt":"do it"}`,
		"missing acceptance ref":                 `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"session_mode":"new","prompt":"do it"}`,
		"native ref with path":                   `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":[],"acceptance_ref":"accept:1","session_mode":"resume","prompt":"do it","native_ref":"session/bad"}`,
		"duplicate artifact ids":                 `{"target_slot":"reviewer","objective_ref":"obj:1","artifact_ids":["art_1","art_1"],"acceptance_ref":"accept:1","session_mode":"new","prompt":"do it"}`,
	}
	for name, rawBody := range invalid {
		t.Run(name, func(t *testing.T) {
			_, e := DecodeRequest(ToolHandoff, []byte(validEnvelope(rawBody)))
			if e == nil || e.Code != CodeInvalidArgument {
				t.Fatalf("invalid handoff error = %v, want INVALID_ARGUMENT", e)
			}
		})
	}

	if len(ToolNames) != 4 {
		t.Fatalf("MCP tool surface changed: %v", ToolNames)
	}
	wantTools := []string{ToolReport, ToolAskHuman, ToolGateWait, ToolHandoff}
	for i, want := range wantTools {
		if ToolNames[i] != want {
			t.Fatalf("ToolNames = %v, want %v", ToolNames, wantTools)
		}
	}
}

func TestCommonCardShapeIsStable(t *testing.T) {
	c := Card{
		Kind: "gate", Title: "Approve plan", EntityRef: "gate_1", Rev: 2,
		Fields:       []CardField{{Label: "question", Value: "Proceed?"}},
		ArtifactRefs: []string{"art_1"}, Actions: []CardAction{{Kind: "decide", Label: "Approve"}},
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"kind"`, `"title"`, `"fields"`, `"artifact_refs"`, `"actions"`, `"entity_ref"`, `"rev"`} {
		if !bytes.Contains(b, []byte(key)) {
			t.Errorf("common card JSON missing %s: %s", key, b)
		}
	}
}
