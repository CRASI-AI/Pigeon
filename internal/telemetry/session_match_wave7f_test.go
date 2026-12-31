package telemetry

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigeon/internal/protocol"
)

// Wave 7f-1 P1-10: non-UUID native references match only the exact normalized
// name. Substring and trailing-12-character fuzzy matches are removed, while
// full UUIDs and unique UUID prefixes keep their identity semantics.
func TestCandidateMatchesSessionRejectsFuzzyNonUUIDRefs(t *testing.T) {
	olderRollout := "rollout-2026-12-27T08-00-00-" + scopedOlderUUID + ".jsonl"
	hexPrefixUUID := "abcdef12-3456-4789-8abc-def012345678"
	digitPrefixUUID := "12345678-1234-4234-8234-123456789012"
	hexRollout := "rollout-2026-12-27T08-00-00-" + hexPrefixUUID + ".jsonl"
	digitRollout := "rollout-2026-12-27T08-00-00-" + digitPrefixUUID + ".jsonl"
	cases := []struct {
		name      string
		candidate string
		query     string
		want      bool
	}{
		{"non-uuid prefix of longer custom ref", "session-custom-10", "session-custom-1", false},
		{"non-uuid ref embedded in longer name", "x-session-custom-1", "session-custom-1", false},
		{"non-uuid suffix of longer custom ref", "session-custom-10", "custom-10", false},
		{"uuid tail is not an identity prefix", olderRollout, "444444444444", false},
		{"uuid suffix after first segment is not a prefix", olderRollout, scopedOlderUUID[9:], false},
		{"single hex char is not a uuid prefix", hexRollout, "a", false},
		{"three hex chars are not a uuid prefix", hexRollout, "abc", false},
		{"digit is not a uuid prefix", digitRollout, "1", false},
		{"seven hex chars are not a uuid prefix", olderRollout, "aaaaaaa", false},
		{"non-uuid ref does not match a uuid candidate", olderRollout, "session-custom-1", false},
		{"eight-char uuid prefix matches", olderRollout, "aaaaaaaa", true},
		{"twelve-char uuid prefix matches", olderRollout, "aaaaaaaa-111", true},
		{"uuid prefix is still a prefix", olderRollout, "aaaaaaaa-111", true},
		{"uppercase uuid prefix still matches", olderRollout, strings.ToUpper("aaaaaaaa-111"), true},
		{"full uuid still matches exactly", olderRollout, scopedOlderUUID, true},
		{"other full uuid does not match", olderRollout, scopedNewerUUID, false},
		{"exact non-uuid ref matches", "session-custom-1", "session-custom-1", true},
		{"normalized exact non-uuid ref matches", "  Session-Custom-1.JSONL ", "session-custom-1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidateMatchesSession(tc.candidate, tc.query); got != tc.want {
				t.Fatalf("candidateMatchesSession(%q, %q) = %v, want %v",
					tc.candidate, tc.query, got, tc.want)
			}
		})
	}
}

func TestIsUUIDPrefixGate(t *testing.T) {
	valid := []string{
		"aaaaaaaa",
		"aaaaaaaa-",
		"aaaaaaaa-111",
		"aaaaaaaa-1111",
		"aaaaaaaa-1111-4",
		"aaaaaaaa-1111-4222-8333",
		"aaaaaaaa-1111-4222-8333-44444444444", // 35 chars
	}
	for _, raw := range valid {
		if !isUUIDPrefix(raw) {
			t.Errorf("isUUIDPrefix(%q) = false, want true", raw)
		}
	}
	invalid := []string{
		"",
		"1",
		"abc",
		"aaaaaaa", // 7 chars
		"aaaaaaaa_111",
		"aaaaaaaa-ggg",
		"aaaaaaaa-1111-4222-8333-444444444444",  // full UUID, not a short prefix
		"aaaaaaaa-1111-4222-8333-4444444444444", // 37 chars
		"session-custom-1",
		"AAAAAAAA-111",
	}
	for _, raw := range invalid {
		if isUUIDPrefix(raw) {
			t.Errorf("isUUIDPrefix(%q) = true, want false", raw)
		}
	}
}

func TestFilterSessionCandidatesExactNonUUIDOnly(t *testing.T) {
	nativeOne := candidateFile{path: "/fixtures/session-custom-1", mod: time.Unix(200, 0)}
	nativeTen := candidateFile{path: "/fixtures/session-custom-10", mod: time.Unix(100, 0)}
	baseText := func(c candidateFile) string { return filepath.Base(c.path) }
	assertPaths := func(t *testing.T, label string, got []candidateFile, want ...candidateFile) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: filtered %d candidates, want %d: %+v", label, len(got), len(want), got)
		}
		for i := range want {
			if got[i].path != want[i].path {
				t.Fatalf("%s: filtered[%d] = %q, want %q", label, i, got[i].path, want[i].path)
			}
		}
	}

	// The exact normalized name wins; the longer lookalike is never a fuzzy
	// match for a non-UUID reference.
	assertPaths(t, "exact among lookalike",
		filterSessionCandidates([]candidateFile{nativeTen, nativeOne}, "session-custom-1", baseText), nativeOne)
	// Only the longer lookalike exists: the requested session is unavailable
	// instead of being attributed the lookalike's telemetry.
	assertPaths(t, "lookalike only",
		filterSessionCandidates([]candidateFile{nativeTen}, "session-custom-1", baseText))
	assertPaths(t, "suffix only",
		filterSessionCandidates([]candidateFile{nativeTen}, "custom-1", baseText))
	assertPaths(t, "non-uuid prefix",
		filterSessionCandidates([]candidateFile{nativeOne, nativeTen}, "session-custom", baseText))

	// A non-UUID reference is not a UUID identity prefix even if it happens to
	// equal the tail of a candidate UUID.
	uuidTail := candidateFile{path: "/fixtures/rollout-2026-12-27T08-00-00-" + scopedOlderUUID + ".jsonl"}
	assertPaths(t, "uuid tail",
		filterSessionCandidates([]candidateFile{uuidTail}, "444444444444", baseText))
	assertPaths(t, "uuid suffix",
		filterSessionCandidates([]candidateFile{uuidTail}, scopedOlderUUID[9:], baseText))
	// Invalid short prefixes never match a UUID candidate, even when the
	// characters happen to be a literal prefix of the candidate UUID.
	hexTail := candidateFile{path: "/fixtures/rollout-2026-12-27T08-00-00-abcdef12-3456-4789-8abc-def012345678.jsonl"}
	digitTail := candidateFile{path: "/fixtures/rollout-2026-12-27T08-00-00-12345678-1234-4234-8234-123456789012.jsonl"}
	assertPaths(t, "single hex char prefix",
		filterSessionCandidates([]candidateFile{hexTail}, "a", baseText))
	assertPaths(t, "three hex chars prefix",
		filterSessionCandidates([]candidateFile{hexTail}, "abc", baseText))
	assertPaths(t, "digit prefix",
		filterSessionCandidates([]candidateFile{digitTail}, "1", baseText))
	assertPaths(t, "seven char prefix",
		filterSessionCandidates([]candidateFile{uuidTail}, "aaaaaaa", baseText))
	// The unique UUID prefix path is retained for 8- and 12-character prefixes.
	assertPaths(t, "unique uuid prefix",
		filterSessionCandidates([]candidateFile{uuidTail}, "aaaaaaaa-111", baseText), uuidTail)
	assertPaths(t, "eight char uuid prefix",
		filterSessionCandidates([]candidateFile{uuidTail}, "aaaaaaaa", baseText), uuidTail)
	// An 8-character prefix shared by two identities remains ambiguous.
	sharedTail := candidateFile{path: "/fixtures/rollout-2026-12-27T08-00-00-" + scopedNewerUUID + ".jsonl"}
	assertPaths(t, "ambiguous eight char uuid prefix",
		filterSessionCandidates([]candidateFile{uuidTail, sharedTail}, "aaaaaaaa", baseText))
}

func TestAgyProviderScopedSnapshotRejectsNonUUIDPrefixLookalike(t *testing.T) {
	root := t.TempDir()
	oldTime := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	transcript := func(id string) string {
		return filepath.Join(root, id, ".system_generated", "logs", "transcript.jsonl")
	}
	writeAgedFixture(t, transcript("session-custom-10"),
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:00Z","input_tokens":200}`+"\n", oldTime)
	p := NewAgyProvider(AgyOptions{Dir: root})
	ctx := context.Background()

	missing := p.SnapshotForSession(ctx, "session-custom-1")
	if missing.Status != protocol.TelemetryStatusUnavailable {
		t.Fatalf("lookalike-only session-custom-1 status = %q note=%q, want unavailable (snapshot=%+v)",
			missing.Status, missing.Note, missing)
	}

	writeAgedFixture(t, transcript("session-custom-1"),
		`{"type":"PLANNER_RESPONSE","created_at":"2026-12-26T10:00:01Z","input_tokens":100}`+"\n", oldTime.Add(time.Hour))
	exact := p.SnapshotForSession(ctx, "session-custom-1")
	if exact.Status != protocol.TelemetryStatusOK || exact.InputTokens != 100 {
		t.Fatalf("exact session-custom-1 snapshot = %+v, want OK with 100 input tokens", exact)
	}
}
