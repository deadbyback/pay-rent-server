package auth

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/deadbyback/pay-rent-server/internal/store"
)

// ErrConfirmationFailed means the code that confirms an irreversible action
// is wrong or expired. It is a 403 and not a 401 so that an app does not take
// it for an expired access token.
var ErrConfirmationFailed = errors.New("confirmation failed")

// DeleteAccount deletes the caller's account and everything that belongs to
// it, after checking the code e-mailed to the account's address (requested
// with StartEmail). All of it happens in one transaction.
//
// The address comes from the account, never from the request, so one cannot
// confirm with a code sent to somebody else. Nothing about the user is
// logged: the account no longer exists afterwards.
func (s *Service) DeleteAccount(ctx context.Context, p Principal, code, ip string) error {
	if !validCodeFormat(code) {
		return ErrInvalidRequest
	}
	if !s.signInsPerIP.allow(ip) {
		return ErrRateLimited
	}

	confirmErr := ErrConfirmationFailed
	var properties int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		user, err := q.LockUser(ctx, p.UserID)
		if errors.Is(err, pgx.ErrNoRows) {
			confirmErr = ErrUnauthorized
			return nil
		}
		if err != nil {
			return err
		}
		ok, err := s.consumeCode(ctx, q, user.Email, code)
		if err != nil || !ok {
			return err // a wrong code still counts as an attempt
		}

		owned, err := q.ListOwnedPropertyIDs(ctx, user.ID)
		if err != nil {
			return fmt.Errorf("list owned properties: %w", err)
		}
		if _, err := q.DeleteUser(ctx, user.ID); err != nil {
			return fmt.Errorf("delete user: %w", err)
		}
		if _, err := q.PromoteOldestFamilyMember(ctx, owned); err != nil {
			return fmt.Errorf("promote heir: %w", err)
		}
		properties, err = q.DeleteOwnerlessProperties(ctx, owned)
		if err != nil {
			return fmt.Errorf("delete properties: %w", err)
		}
		confirmErr = nil
		return nil
	})
	if err != nil {
		return err
	}
	if confirmErr != nil {
		return confirmErr
	}
	s.log.InfoContext(ctx, "account deleted", "properties_deleted", properties)
	return nil
}

// consumeCode checks a one-time code for an address and, when it is right,
// uses it up. A wrong code costs an attempt; an expired or exhausted one is
// removed. It runs inside the caller's transaction.
func (s *Service) consumeCode(ctx context.Context, q *store.Queries, email, code string) (bool, error) {
	email, ok := NormalizeEmail(email)
	if !ok {
		return false, nil
	}
	row, err := q.GetEmailCodeForUpdate(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !s.now().Before(row.ExpiresAt) || row.Attempts >= maxCodeAttempts {
		return false, q.DeleteEmailCode(ctx, email)
	}
	if !hmac.Equal(row.CodeHash, hashCode(s.codeSecret, email, code)) {
		return false, q.IncrementEmailCodeAttempts(ctx, email)
	}
	return true, q.DeleteEmailCode(ctx, email)
}
