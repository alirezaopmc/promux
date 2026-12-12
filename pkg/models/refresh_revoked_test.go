package models

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAccountMetaRefreshRevokedAtRoundTrip(t *testing.T) {
	raw := `{"name":"alpha","enabled":true,"refresh_revoked_at":"2026-12-03T10:00:00Z"}`
	var acct AccountMeta
	if err := json.Unmarshal([]byte(raw), &acct); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if acct.RefreshRevokedAt == nil || acct.RefreshRevokedAt.UTC().Hour() != 10 {
		t.Fatalf("expected parsed RefreshRevokedAt, got %v", acct.RefreshRevokedAt)
	}

	out, err := json.Marshal(acct)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"refresh_revoked_at"`) {
		t.Fatalf("expected marshalled refresh_revoked_at, got %s", out)
	}

	clean := AccountMeta{Name: "beta", Enabled: true}
	out, err = json.Marshal(clean)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "refresh_revoked_at") {
		t.Fatalf("expected refresh_revoked_at omitted when unset, got %s", out)
	}
}
