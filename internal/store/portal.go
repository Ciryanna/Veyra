package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrPortalNotConfigured = errors.New("该团队尚未开通门户账号")
	ErrPortalDisabled      = errors.New("该团队门户账号已停用")
	ErrTOTPReplayed        = errors.New("该动态验证码已使用，请等待下一周期")
	ErrSessionInvalid      = errors.New("登录会话无效或已过期")
)

// TeamPortalStatus 是供超管端展示的脱敏门户状态摘要（不含密码哈希与 TOTP 密钥）。
type TeamPortalStatus struct {
	TeamID         int64
	TeamName       string
	Configured     bool
	Enabled        bool
	TOTPEnabled    bool
	ActiveSessions int64
	CreatedAt      int64
	UpdatedAt      int64
	LastLoginAt    *int64
}

// TeamPortalAccount 是内部认证层使用的完整团队门户账号记录。
type TeamPortalAccount struct {
	TeamID       int64
	TeamName     string
	PasswordHash string
	TOTPSecret   string // 已解密的 Base32 密钥
	TOTPEnabled  bool
	LastTOTPStep int64
	Enabled      bool
	CreatedAt    int64
	UpdatedAt    int64
	LastLoginAt  *int64
}

// EnableTeamPortal 为指定团队开通（或重新签发）公网门户登录账号。
// 若 customPassword 为空则自动生成高熵初始密码；若尚无 TOTP 密钥则生成新密钥并标记为待首次绑定。
// 操作会吊销该团队的全部已有会话，返回的明文密码仅展示这一次。
func (s *Store) EnableTeamPortal(ctx context.Context, teamName, customPassword string) (string, TeamPortalStatus, error) {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return "", TeamPortalStatus{}, err
	}
	plainPwd := strings.TrimSpace(customPassword)
	if plainPwd == "" {
		plainPwd, err = GeneratePortalPassword()
		if err != nil {
			return "", TeamPortalStatus{}, err
		}
	}
	pwdHash, err := HashPassword(plainPwd)
	if err != nil {
		return "", TeamPortalStatus{}, err
	}
	now := time.Now().UnixMilli()

	err = s.WithinTx(ctx, func(tx *Store) error {
		var existingSecret string
		var existingTOTPEnabled int
		err := tx.q.QueryRowContext(ctx,
			`SELECT totp_secret, totp_enabled FROM team_portal_accounts WHERE team_id = ?`,
			team.ID).Scan(&existingSecret, &existingTOTPEnabled)
		if errors.Is(err, sql.ErrNoRows) {
			rawSecret, gerr := GenerateTOTPSecret()
			if gerr != nil {
				return gerr
			}
			storedSecret, eerr := tx.encryptSecret(rawSecret)
			if eerr != nil {
				return eerr
			}
			_, ierr := tx.q.ExecContext(ctx, `
				INSERT INTO team_portal_accounts (
					team_id, password_hash, totp_secret, totp_enabled, last_totp_step, enabled, created_at, updated_at
				) VALUES (?, ?, ?, 0, 0, 1, ?, ?)`,
				team.ID, pwdHash, storedSecret, now, now)
			if ierr != nil {
				return fmt.Errorf("创建团队门户账号: %w", ierr)
			}
		} else if err != nil {
			return fmt.Errorf("查询团队门户账号: %w", err)
		} else {
			// 已存在账号：更新密码并确保启用；若缺少 TOTP 密钥则补发
			storedSecret := existingSecret
			totpEnabled := existingTOTPEnabled
			if strings.TrimSpace(storedSecret) == "" {
				rawSecret, gerr := GenerateTOTPSecret()
				if gerr != nil {
					return gerr
				}
				storedSecret, err = tx.encryptSecret(rawSecret)
				if err != nil {
					return err
				}
				totpEnabled = 0
			}
			_, uerr := tx.q.ExecContext(ctx, `
				UPDATE team_portal_accounts
				SET password_hash = ?, totp_secret = ?, totp_enabled = ?, enabled = 1, updated_at = ?
				WHERE team_id = ?`,
				pwdHash, storedSecret, totpEnabled, now, team.ID)
			if uerr != nil {
				return fmt.Errorf("更新团队门户账号: %w", uerr)
			}
		}
		_, derr := tx.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, team.ID)
		return derr
	})
	if err != nil {
		return "", TeamPortalStatus{}, err
	}
	st, err := s.GetTeamPortalStatus(ctx, team.Name)
	return plainPwd, st, err
}

// ResetTeamPortalPassword 重置团队门户密码（保留已有 TOTP 绑定状态），并吊销该团队全部会话。
func (s *Store) ResetTeamPortalPassword(ctx context.Context, teamName, customPassword string) (string, TeamPortalStatus, error) {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return "", TeamPortalStatus{}, err
	}
	plainPwd := strings.TrimSpace(customPassword)
	if plainPwd == "" {
		plainPwd, err = GeneratePortalPassword()
		if err != nil {
			return "", TeamPortalStatus{}, err
		}
	}
	pwdHash, err := HashPassword(plainPwd)
	if err != nil {
		return "", TeamPortalStatus{}, err
	}
	now := time.Now().UnixMilli()
	err = s.WithinTx(ctx, func(tx *Store) error {
		res, uerr := tx.q.ExecContext(ctx, `
			UPDATE team_portal_accounts
			SET password_hash = ?, updated_at = ?
			WHERE team_id = ?`, pwdHash, now, team.ID)
		if uerr != nil {
			return fmt.Errorf("重置门户密码: %w", uerr)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrPortalNotConfigured
		}
		_, derr := tx.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, team.ID)
		return derr
	})
	if err != nil {
		return "", TeamPortalStatus{}, err
	}
	st, err := s.GetTeamPortalStatus(ctx, team.Name)
	return plainPwd, st, err
}

// ChangeTeamPortalPassword 允许已登录团队自助修改密码，并吊销除当前会话外的其余全部会话。
func (s *Store) ChangeTeamPortalPassword(ctx context.Context, teamID int64, currentPassword, newPassword, keepRawToken string) error {
	acc, err := s.GetTeamPortalAccountByTeamID(ctx, teamID)
	if err != nil {
		return err
	}
	if !VerifyPassword(currentPassword, acc.PasswordHash) {
		return fmt.Errorf("当前密码不正确")
	}
	newHash, err := HashPassword(strings.TrimSpace(newPassword))
	if err != nil {
		return err
	}
	keepHash := ""
	if keepRawToken != "" {
		keepHash = hashSessionToken(keepRawToken)
	}
	now := time.Now().UnixMilli()
	return s.WithinTx(ctx, func(tx *Store) error {
		if _, uerr := tx.q.ExecContext(ctx, `
			UPDATE team_portal_accounts SET password_hash = ?, updated_at = ? WHERE team_id = ?`,
			newHash, now, teamID); uerr != nil {
			return fmt.Errorf("更新门户密码: %w", uerr)
		}
		if keepHash != "" {
			_, derr := tx.q.ExecContext(ctx,
				`DELETE FROM team_portal_sessions WHERE team_id = ? AND token_hash <> ?`,
				teamID, keepHash)
			return derr
		}
		_, derr := tx.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, teamID)
		return derr
	})
}

// ResetTeamPortalTOTP 为团队重新生成 TOTP 密钥并将 totp_enabled 置 0（下次登录强制重新扫码绑定），
// 同时吊销该团队全部已有会话。
func (s *Store) ResetTeamPortalTOTP(ctx context.Context, teamName string) (TeamPortalStatus, error) {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return TeamPortalStatus{}, err
	}
	rawSecret, err := GenerateTOTPSecret()
	if err != nil {
		return TeamPortalStatus{}, err
	}
	storedSecret, err := s.encryptSecret(rawSecret)
	if err != nil {
		return TeamPortalStatus{}, err
	}
	now := time.Now().UnixMilli()
	err = s.WithinTx(ctx, func(tx *Store) error {
		res, uerr := tx.q.ExecContext(ctx, `
			UPDATE team_portal_accounts
			SET totp_secret = ?, totp_enabled = 0, last_totp_step = 0, updated_at = ?
			WHERE team_id = ?`, storedSecret, now, team.ID)
		if uerr != nil {
			return fmt.Errorf("重置团队 TOTP: %w", uerr)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrPortalNotConfigured
		}
		_, derr := tx.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, team.ID)
		return derr
	})
	if err != nil {
		return TeamPortalStatus{}, err
	}
	return s.GetTeamPortalStatus(ctx, team.Name)
}

// SetTeamPortalEnabled 启用或停用团队门户登录；停用时立即吊销该团队全部活跃会话。
func (s *Store) SetTeamPortalEnabled(ctx context.Context, teamName string, enabled bool) (TeamPortalStatus, error) {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return TeamPortalStatus{}, err
	}
	now := time.Now().UnixMilli()
	enVal := 0
	if enabled {
		enVal = 1
	}
	err = s.WithinTx(ctx, func(tx *Store) error {
		res, uerr := tx.q.ExecContext(ctx, `
			UPDATE team_portal_accounts SET enabled = ?, updated_at = ? WHERE team_id = ?`,
			enVal, now, team.ID)
		if uerr != nil {
			return fmt.Errorf("更新门户启停状态: %w", uerr)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return ErrPortalNotConfigured
		}
		if !enabled {
			if _, derr := tx.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, team.ID); derr != nil {
				return derr
			}
		}
		return nil
	})
	if err != nil {
		return TeamPortalStatus{}, err
	}
	return s.GetTeamPortalStatus(ctx, team.Name)
}

// RevokeTeamPortalSessions 立即踢下线指定团队的全部门户会话（不改密码与 OTP）。
func (s *Store) RevokeTeamPortalSessions(ctx context.Context, teamName string) (int64, error) {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return 0, err
	}
	res, err := s.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, team.ID)
	if err != nil {
		return 0, fmt.Errorf("吊销团队会话: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// DeleteTeamPortal 彻底移除团队门户账号与全部会话。
func (s *Store) DeleteTeamPortal(ctx context.Context, teamName string) error {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return err
	}
	return s.WithinTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE team_id = ?`, team.ID); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `DELETE FROM team_portal_accounts WHERE team_id = ?`, team.ID)
		return err
	})
}

// GetTeamPortalStatus 查询单个团队的门户状态摘要（未开通时 Configured=false，不报错）。
func (s *Store) GetTeamPortalStatus(ctx context.Context, teamName string) (TeamPortalStatus, error) {
	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return TeamPortalStatus{}, err
	}
	now := time.Now().UnixMilli()
	st := TeamPortalStatus{TeamID: team.ID, TeamName: team.Name}
	var totpEn, en int
	var lastLogin sql.NullInt64
	err = s.q.QueryRowContext(ctx, `
		SELECT a.totp_enabled, a.enabled, a.created_at, a.updated_at, a.last_login_at,
		       (SELECT COUNT(*) FROM team_portal_sessions s WHERE s.team_id = a.team_id AND s.expires_at > ?)
		FROM team_portal_accounts a
		WHERE a.team_id = ?`, now, team.ID).
		Scan(&totpEn, &en, &st.CreatedAt, &st.UpdatedAt, &lastLogin, &st.ActiveSessions)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return TeamPortalStatus{}, fmt.Errorf("读取团队门户状态: %w", err)
	}
	st.Configured = true
	st.TOTPEnabled = totpEn == 1
	st.Enabled = en == 1
	if lastLogin.Valid {
		v := lastLogin.Int64
		st.LastLoginAt = &v
	}
	return st, nil
}

// ListTeamPortalStatuses 一次性读取全部已开通门户的团队状态（按 team_id 索引，供超管列表复用）。
func (s *Store) ListTeamPortalStatuses(ctx context.Context) (map[int64]TeamPortalStatus, error) {
	now := time.Now().UnixMilli()
	rows, err := s.q.QueryContext(ctx, `
		SELECT a.team_id, t.name, a.totp_enabled, a.enabled, a.created_at, a.updated_at, a.last_login_at,
		       (SELECT COUNT(*) FROM team_portal_sessions s WHERE s.team_id = a.team_id AND s.expires_at > ?)
		FROM team_portal_accounts a
		JOIN teams t ON t.id = a.team_id`, now)
	if err != nil {
		return nil, fmt.Errorf("列出团队门户状态: %w", err)
	}
	defer rows.Close()
	out := make(map[int64]TeamPortalStatus)
	for rows.Next() {
		var st TeamPortalStatus
		var totpEn, en int
		var lastLogin sql.NullInt64
		if err := rows.Scan(&st.TeamID, &st.TeamName, &totpEn, &en, &st.CreatedAt, &st.UpdatedAt, &lastLogin, &st.ActiveSessions); err != nil {
			return nil, err
		}
		st.Configured = true
		st.TOTPEnabled = totpEn == 1
		st.Enabled = en == 1
		if lastLogin.Valid {
			v := lastLogin.Int64
			st.LastLoginAt = &v
		}
		out[st.TeamID] = st
	}
	return out, rows.Err()
}

func (s *Store) scanPortalAccount(row *sql.Row) (TeamPortalAccount, error) {
	var a TeamPortalAccount
	var storedSecret string
	var totpEn, en int
	var lastLogin sql.NullInt64
	err := row.Scan(
		&a.TeamID, &a.TeamName, &a.PasswordHash, &storedSecret,
		&totpEn, &a.LastTOTPStep, &en, &a.CreatedAt, &a.UpdatedAt, &lastLogin,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TeamPortalAccount{}, ErrPortalNotConfigured
	}
	if err != nil {
		return TeamPortalAccount{}, fmt.Errorf("读取团队门户账号: %w", err)
	}
	plainSecret, err := s.decryptSecret(storedSecret)
	if err != nil {
		return TeamPortalAccount{}, fmt.Errorf("解密团队 TOTP 密钥: %w", err)
	}
	a.TOTPSecret = plainSecret
	a.TOTPEnabled = totpEn == 1
	a.Enabled = en == 1
	if lastLogin.Valid {
		v := lastLogin.Int64
		a.LastLoginAt = &v
	}
	return a, nil
}

// GetTeamPortalAccountByTeamName 按团队名读取完整门户账号（含已解密 TOTP 密钥）。
func (s *Store) GetTeamPortalAccountByTeamName(ctx context.Context, teamName string) (TeamPortalAccount, error) {
	row := s.q.QueryRowContext(ctx, `
		SELECT a.team_id, t.name, a.password_hash, a.totp_secret,
		       a.totp_enabled, a.last_totp_step, a.enabled, a.created_at, a.updated_at, a.last_login_at
		FROM team_portal_accounts a
		JOIN teams t ON t.id = a.team_id
		WHERE t.name = ?`, strings.TrimSpace(teamName))
	return s.scanPortalAccount(row)
}

// GetTeamPortalAccountByTeamID 按团队 ID 读取完整门户账号（含已解密 TOTP 密钥）。
func (s *Store) GetTeamPortalAccountByTeamID(ctx context.Context, teamID int64) (TeamPortalAccount, error) {
	row := s.q.QueryRowContext(ctx, `
		SELECT a.team_id, t.name, a.password_hash, a.totp_secret,
		       a.totp_enabled, a.last_totp_step, a.enabled, a.created_at, a.updated_at, a.last_login_at
		FROM team_portal_accounts a
		JOIN teams t ON t.id = a.team_id
		WHERE a.team_id = ?`, teamID)
	return s.scanPortalAccount(row)
}

// ActivateTeamPortalTOTP 在首次登录完成扫码验证后原子激活 TOTP 并记录已消费的时间步。
func (s *Store) ActivateTeamPortalTOTP(ctx context.Context, teamID int64, step int64) error {
	now := time.Now().UnixMilli()
	res, err := s.q.ExecContext(ctx, `
		UPDATE team_portal_accounts
		SET totp_enabled = 1, last_totp_step = ?, last_login_at = ?, updated_at = ?
		WHERE team_id = ? AND enabled = 1`, step, now, now, teamID)
	if err != nil {
		return fmt.Errorf("激活团队 TOTP: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrPortalDisabled
	}
	return nil
}

// ConsumeTeamPortalTOTPStep 原子推进 last_totp_step 以防止同一 30s 窗口验证码并发/重复使用。
func (s *Store) ConsumeTeamPortalTOTPStep(ctx context.Context, teamID int64, step int64) error {
	now := time.Now().UnixMilli()
	res, err := s.q.ExecContext(ctx, `
		UPDATE team_portal_accounts
		SET last_totp_step = ?, last_login_at = ?
		WHERE team_id = ? AND enabled = 1 AND totp_enabled = 1 AND last_totp_step < ?`,
		step, now, teamID, step)
	if err != nil {
		return fmt.Errorf("更新 TOTP 时间步: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrTOTPReplayed
	}
	return nil
}

// CreateTeamPortalSession 为已认证团队签发服务端随机会话令牌，并顺手清理该团队过期会话。
func (s *Store) CreateTeamPortalSession(ctx context.Context, teamID int64, ttl time.Duration) (rawToken string, expiresAt int64, err error) {
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	raw, hashHex, err := generateSessionToken()
	if err != nil {
		return "", 0, err
	}
	now := time.Now()
	nowMs := now.UnixMilli()
	expMs := now.Add(ttl).UnixMilli()
	err = s.WithinTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx,
			`DELETE FROM team_portal_sessions WHERE team_id = ? AND expires_at <= ?`,
			teamID, nowMs); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `
			INSERT INTO team_portal_sessions (token_hash, team_id, created_at, expires_at, last_seen_at)
			VALUES (?, ?, ?, ?, ?)`, hashHex, teamID, nowMs, expMs, nowMs)
		return err
	})
	if err != nil {
		return "", 0, fmt.Errorf("创建门户会话: %w", err)
	}
	return raw, expMs, nil
}

// LookupTeamPortalSession 校验 Cookie 令牌是否有效（未过期且对应团队门户仍处于启用状态），返回绑定团队。
func (s *Store) LookupTeamPortalSession(ctx context.Context, rawToken string, now time.Time) (Team, error) {
	if strings.TrimSpace(rawToken) == "" {
		return Team{}, ErrSessionInvalid
	}
	hashHex := hashSessionToken(rawToken)
	nowMs := now.UnixMilli()
	var teamID int64
	var expiresAt int64
	var enabled int
	err := s.q.QueryRowContext(ctx, `
		SELECT s.team_id, s.expires_at, a.enabled
		FROM team_portal_sessions s
		JOIN team_portal_accounts a ON a.team_id = s.team_id
		WHERE s.token_hash = ?`, hashHex).Scan(&teamID, &expiresAt, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return Team{}, ErrSessionInvalid
	}
	if err != nil {
		return Team{}, fmt.Errorf("查询门户会话: %w", err)
	}
	if enabled != 1 || expiresAt <= nowMs {
		_, _ = s.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE token_hash = ?`, hashHex)
		return Team{}, ErrSessionInvalid
	}
	return s.GetTeamByID(ctx, teamID)
}

// DeleteTeamPortalSession 退出登录时立即销毁服务端会话。
func (s *Store) DeleteTeamPortalSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.q.ExecContext(ctx, `DELETE FROM team_portal_sessions WHERE token_hash = ?`, hashSessionToken(rawToken))
	return err
}

// VKeyBelongsToTeam 严格校验目标虚拟 Key 是否归属于指定 teamID（防越权操作）。
func (s *Store) VKeyBelongsToTeam(ctx context.Context, appName string, teamID int64) (bool, error) {
	var owner int64
	err := s.q.QueryRowContext(ctx, `SELECT team_id FROM vkeys WHERE app_name = ?`, strings.TrimSpace(appName)).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrVKeyNotFound
	}
	if err != nil {
		return false, fmt.Errorf("校验 vkey 归属: %w", err)
	}
	return owner == teamID, nil
}
