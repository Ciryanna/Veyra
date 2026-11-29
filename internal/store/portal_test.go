package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPasswordHashAndTOTP(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("expected error for <8 char password")
	}
	h, err := HashPassword("StrongPass-2026!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword("StrongPass-2026!", h) {
		t.Fatal("VerifyPassword failed for valid password")
	}
	if VerifyPassword("WrongPass-2026!", h) {
		t.Fatal("VerifyPassword accepted wrong password")
	}

	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	uri := BuildOTPAuthURI("Veyra", "alpha", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/Veyra:alpha?") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("unexpected otpauth URI: %s", uri)
	}

	now := time.Unix(1735689600, 0)
	code, step, err := GenerateTOTPAt(secret, now)
	if err != nil || len(code) != 6 {
		t.Fatalf("GenerateTOTPAt failed: code=%q err=%v", code, err)
	}
	if gotStep, ok := VerifyTOTP(secret, code, now); !ok || gotStep != step {
		t.Fatalf("VerifyTOTP exact failed: gotStep=%d want=%d ok=%v", gotStep, step, ok)
	}
	// ±30s skew tolerated
	if gotStep, ok := VerifyTOTP(secret, code, now.Add(30*time.Second)); !ok || gotStep != step {
		t.Fatalf("VerifyTOTP +30s skew failed: gotStep=%d ok=%v", gotStep, ok)
	}
	// +65s rejected
	if _, ok := VerifyTOTP(secret, code, now.Add(65*time.Second)); ok {
		t.Fatal("VerifyTOTP should reject >30s skew")
	}
	if _, ok := VerifyTOTP(secret, "abcdef", now); ok {
		t.Fatal("VerifyTOTP should reject non-digits")
	}
}

func TestStoreTeamPortalLifecycleAndEncryption(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "portal.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := st.SetCryptoKey("test-portal-master-key"); err != nil {
		t.Fatalf("SetCryptoKey: %v", err)
	}
	team, err := st.UpsertTeam(ctx, Team{Name: "alpha", Description: "Alpha Team"})
	if err != nil {
		t.Fatalf("UpsertTeam: %v", err)
	}

	pwd, secret, status, err := st.EnableTeamPortal(ctx, "alpha", "")
	if err != nil {
		t.Fatalf("EnableTeamPortal: %v", err)
	}
	if pwd == "" || secret == "" || !status.Configured || !status.Enabled || !status.TOTPEnabled {
		t.Fatalf("unexpected initial portal status: pwd=%q secret=%q status=%+v", pwd, secret, status)
	}

	// Verify TOTP secret is encrypted at rest in SQLite
	var rawStoredSecret string
	if err := st.db.QueryRowContext(ctx, `SELECT totp_secret FROM team_portal_accounts WHERE team_id = ?`, team.ID).Scan(&rawStoredSecret); err != nil {
		t.Fatalf("read raw totp_secret: %v", err)
	}
	if !IsEncryptedSecret(rawStoredSecret) {
		t.Fatalf("expected totp_secret to be AES-GCM encrypted, got %q", rawStoredSecret)
	}

	acc, err := st.GetTeamPortalAccountByTeamName(ctx, "alpha")
	if err != nil {
		t.Fatalf("GetTeamPortalAccountByTeamName: %v", err)
	}
	if !VerifyPassword(pwd, acc.PasswordHash) || acc.TOTPSecret != secret {
		t.Fatal("initial password or secret did not verify")
	}

	// Verify TOTP replay protection
	now := time.Unix(1735689600, 0)
	_, step1, _ := GenerateTOTPAt(acc.TOTPSecret, now)
	if err := st.ConsumeTeamPortalTOTPStep(ctx, team.ID, step1); err != nil {
		t.Fatalf("ConsumeTeamPortalTOTPStep first step: %v", err)
	}
	if err := st.ConsumeTeamPortalTOTPStep(ctx, team.ID, step1); !errors.Is(err, ErrTOTPReplayed) {
		t.Fatalf("expected ErrTOTPReplayed on same step, got %v", err)
	}
	if err := st.ConsumeTeamPortalTOTPStep(ctx, team.ID, step1+1); err != nil {
		t.Fatalf("ConsumeTeamPortalTOTPStep next step failed: %v", err)
	}

	// Session create & lookup
	tok, _, err := st.CreateTeamPortalSession(ctx, team.ID, time.Hour)
	if err != nil {
		t.Fatalf("CreateTeamPortalSession: %v", err)
	}
	gotTeam, err := st.LookupTeamPortalSession(ctx, tok, time.Now())
	if err != nil || gotTeam.ID != team.ID {
		t.Fatalf("LookupTeamPortalSession failed: team=%+v err=%v", gotTeam, err)
	}

	// Reset TOTP generates new secret, keeps totp_enabled=true, and revokes sessions
	newSecret, stAfterReset, err := st.ResetTeamPortalTOTP(ctx, "alpha")
	if err != nil {
		t.Fatalf("ResetTeamPortalTOTP: %v", err)
	}
	if newSecret == "" || newSecret == secret || !stAfterReset.TOTPEnabled || stAfterReset.ActiveSessions != 0 {
		t.Fatalf("expected new TOTP secret, totp_enabled=true, and 0 sessions after reset, got secret=%q status=%+v", newSecret, stAfterReset)
	}
	if _, err := st.LookupTeamPortalSession(ctx, tok, time.Now()); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid after TOTP reset, got %v", err)
	}

	// Disable revokes sessions too
	tok2, _, _ := st.CreateTeamPortalSession(ctx, team.ID, time.Hour)
	if _, err := st.SetTeamPortalEnabled(ctx, "alpha", false); err != nil {
		t.Fatalf("SetTeamPortalEnabled(false): %v", err)
	}
	if _, err := st.LookupTeamPortalSession(ctx, tok2, time.Now()); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("expected ErrSessionInvalid after disable, got %v", err)
	}
}
