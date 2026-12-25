package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/deadbyback/pay-rent-server/internal/auth"
	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
	syncsvc "github.com/deadbyback/pay-rent-server/internal/sync"
)

// server implements the generated strict interface.
type server struct {
	db      Pinger
	auth    *auth.Service
	sync    *syncsvc.Service
	release string
}

var _ gen.StrictServerInterface = (*server)(nil)

func (s *server) GetHealth(context.Context, gen.GetHealthRequestObject) (gen.GetHealthResponseObject, error) {
	return gen.GetHealth200JSONResponse{Status: "ok", Release: s.release}, nil
}

func (s *server) GetReady(ctx context.Context, _ gen.GetReadyRequestObject) (gen.GetReadyResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := s.db.Ping(ctx); err != nil {
		return nil, errDatabaseUnavailable
	}
	return gen.GetReady200JSONResponse{Status: "ready"}, nil
}

func (s *server) StartEmailSignIn(ctx context.Context, req gen.StartEmailSignInRequestObject) (gen.StartEmailSignInResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	c := client(ctx)
	if err := s.auth.StartEmail(ctx, req.Body.Email, c.locale, c.ip); err != nil {
		return nil, err
	}
	return gen.StartEmailSignIn204Response{}, nil
}

func (s *server) VerifyEmailSignIn(ctx context.Context, req gen.VerifyEmailSignInRequestObject) (gen.VerifyEmailSignInResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	c := client(ctx)
	res, err := s.auth.VerifyEmail(ctx, req.Body.Email, req.Body.Code, device(req.Body.Device), c.locale, c.ip)
	if err != nil {
		return nil, err
	}
	return gen.VerifyEmailSignIn200JSONResponse(authResult(res)), nil
}

func (s *server) GoogleSignIn(ctx context.Context, req gen.GoogleSignInRequestObject) (gen.GoogleSignInResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	c := client(ctx)
	res, err := s.auth.SignInGoogle(ctx, req.Body.IdToken, device(req.Body.Device), c.locale, c.ip)
	if err != nil {
		return nil, err
	}
	return gen.GoogleSignIn200JSONResponse(authResult(res)), nil
}

func (s *server) RefreshTokens(ctx context.Context, req gen.RefreshTokensRequestObject) (gen.RefreshTokensResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	res, err := s.auth.Refresh(ctx, req.Body.RefreshToken)
	if err != nil {
		return nil, err
	}
	return gen.RefreshTokens200JSONResponse(authResult(res)), nil
}

func (s *server) Logout(ctx context.Context, _ gen.LogoutRequestObject) (gen.LogoutResponseObject, error) {
	if err := s.auth.Logout(ctx, principal(ctx)); err != nil {
		return nil, err
	}
	return gen.Logout204Response{}, nil
}

func (s *server) GetMe(ctx context.Context, _ gen.GetMeRequestObject) (gen.GetMeResponseObject, error) {
	u, err := s.auth.GetUser(ctx, principal(ctx))
	if err != nil {
		return nil, err
	}
	return gen.GetMe200JSONResponse(user(u)), nil
}

func (s *server) UpdateMe(ctx context.Context, req gen.UpdateMeRequestObject) (gen.UpdateMeResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	p := principal(ctx)
	if req.Body.Locale == nil {
		u, err := s.auth.GetUser(ctx, p)
		if err != nil {
			return nil, err
		}
		return gen.UpdateMe200JSONResponse(user(u)), nil
	}
	u, err := s.auth.UpdateLocale(ctx, p, string(*req.Body.Locale))
	if err != nil {
		return nil, err
	}
	return gen.UpdateMe200JSONResponse(user(u)), nil
}

func (s *server) DeleteMe(ctx context.Context, req gen.DeleteMeRequestObject) (gen.DeleteMeResponseObject, error) {
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	if err := s.auth.DeleteAccount(ctx, principal(ctx), req.Body.Code, client(ctx).ip); err != nil {
		return nil, err
	}
	return gen.DeleteMe204Response{}, nil
}

func (s *server) ListSessions(ctx context.Context, _ gen.ListSessionsRequestObject) (gen.ListSessionsResponseObject, error) {
	p := principal(ctx)
	rows, err := s.auth.ListSessions(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]gen.Session, 0, len(rows))
	for _, r := range rows {
		out = append(out, gen.Session{
			Id:         r.ID,
			DeviceName: r.DeviceName,
			Platform:   gen.SessionPlatform(r.Platform),
			AppVersion: r.AppVersion,
			CreatedAt:  r.CreatedAt,
			LastSeenAt: r.LastSeenAt,
			Current:    r.ID == p.SessionID,
		})
	}
	return gen.ListSessions200JSONResponse{Sessions: out}, nil
}

func (s *server) RevokeSession(ctx context.Context, req gen.RevokeSessionRequestObject) (gen.RevokeSessionResponseObject, error) {
	if err := s.auth.RevokeSession(ctx, principal(ctx), req.SessionId); err != nil {
		return nil, err
	}
	return gen.RevokeSession204Response{}, nil
}

func (s *server) PushChanges(ctx context.Context, req gen.PushChangesRequestObject) (gen.PushChangesResponseObject, error) {
	if err := checkSchemaVersion(req.Params.XSchemaVersion); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, auth.ErrInvalidRequest
	}
	changes := make([]syncsvc.Change, len(req.Body.Changes))
	for i, c := range req.Body.Changes {
		changes[i] = syncsvc.Change{Table: string(c.Table), PropertyID: c.PropertyId, Row: c.Row}
	}
	p := principal(ctx)
	results, err := s.sync.Push(ctx, syncsvc.Actor{UserID: p.UserID, SessionID: p.SessionID}, changes)
	if err != nil {
		return nil, err
	}
	out := make([]gen.PushResult, len(results))
	for i, r := range results {
		out[i] = gen.PushResult{
			Id:       r.ID,
			Table:    r.Table,
			Status:   gen.PushResultStatus(r.Status),
			WinnerId: r.WinnerID,
		}
		if r.Version != 0 {
			v := r.Version
			out[i].Version = &v
		}
		if r.Error != "" {
			e := r.Error
			out[i].Error = &e
		}
		if r.ServerRow != nil {
			row := r.ServerRow
			out[i].ServerRow = &row
		}
	}
	return gen.PushChanges200JSONResponse{Results: out}, nil
}

func (s *server) PullChanges(ctx context.Context, req gen.PullChangesRequestObject) (gen.PullChangesResponseObject, error) {
	if err := checkSchemaVersion(req.Params.XSchemaVersion); err != nil {
		return nil, err
	}
	var cursor string
	if req.Params.Cursor != nil {
		cursor = *req.Params.Cursor
	}
	var limit int
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
		if limit < 1 || limit > syncsvc.MaxPullLimit {
			return nil, auth.ErrInvalidRequest
		}
	}
	page, err := s.sync.Pull(ctx, principal(ctx).UserID, cursor, limit)
	if err != nil {
		return nil, err
	}
	changes := make([]gen.PullChange, len(page.Changes))
	for i, c := range page.Changes {
		changes[i] = gen.PullChange{Table: gen.SyncTable(c.Table), PropertyId: c.PropertyID, Version: c.Version, Row: c.Row}
	}
	return gen.PullChanges200JSONResponse{Changes: changes, Revoked: page.Revoked, Cursor: page.Cursor, HasMore: page.HasMore}, nil
}

// checkSchemaVersion refuses an app whose database schema is older than the
// server still reads (BACKEND.md §7.7).
func checkSchemaVersion(v int) error {
	if v < syncsvc.MinSchemaVersion {
		return errUpgradeRequired
	}
	return nil
}

// publicOperations need no access token; everything else does.
var publicOperations = map[string]bool{
	"GetHealth":         true,
	"GetReady":          true,
	"StartEmailSignIn":  true,
	"VerifyEmailSignIn": true,
	"GoogleSignIn":      true,
	"RefreshTokens":     true,
}

// requireAuth verifies the bearer token on non-public operations and puts
// the caller into the context.
func requireAuth(svc *auth.Service) gen.StrictMiddlewareFunc {
	return func(next gen.StrictHandlerFunc, operationID string) gen.StrictHandlerFunc {
		if publicOperations[operationID] {
			return next
		}
		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			token, ok := bearerToken(r)
			if !ok {
				return nil, auth.ErrUnauthorized
			}
			p, err := svc.Authenticate(ctx, token)
			if err != nil {
				return nil, err
			}
			return next(context.WithValue(ctx, principalKey{}, p), w, r, req)
		}
	}
}

func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", false
	}
	return strings.TrimSpace(token), true
}

type principalKey struct{}

func principal(ctx context.Context) auth.Principal {
	p, _ := ctx.Value(principalKey{}).(auth.Principal)
	return p
}

type clientKey struct{}

type clientInfo struct {
	ip     string
	locale string
}

// withClient records the caller's IP (set by a ClientIPFrom* middleware)
// and preferred language, for rate limits and the email language.
func withClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := clientInfo{
			ip:     middleware.GetClientIP(r.Context()),
			locale: auth.NormalizeLocale(r.Header.Get("Accept-Language")),
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, c)))
	})
}

func client(ctx context.Context) clientInfo {
	c, _ := ctx.Value(clientKey{}).(clientInfo)
	return c
}

func device(d gen.Device) auth.Device {
	out := auth.Device{Name: d.Name, Platform: string(d.Platform), AppVersion: d.AppVersion}
	if d.SchemaVersion != nil {
		v := int32(min(*d.SchemaVersion, 1<<30)) //nolint:gosec // clamped above
		out.SchemaVersion = &v
	}
	return out
}

func user(u auth.User) gen.User {
	methods := make([]gen.UserSignInMethods, 0, len(u.SignInMethods))
	for _, m := range u.SignInMethods {
		methods = append(methods, gen.UserSignInMethods(m))
	}
	return gen.User{
		Id:            u.ID,
		Email:         u.Email,
		Locale:        gen.Locale(u.Locale),
		CreatedAt:     u.CreatedAt,
		SignInMethods: methods,
	}
}

func authResult(r auth.Result) gen.AuthResult {
	return gen.AuthResult{
		TokenType:        "Bearer",
		AccessToken:      r.AccessToken,
		AccessExpiresAt:  r.AccessExpiresAt,
		RefreshToken:     r.RefreshToken,
		RefreshExpiresAt: r.RefreshExpiresAt,
		SessionId:        r.SessionID,
		User:             user(r.User),
		IsNewUser:        r.IsNewUser,
	}
}
