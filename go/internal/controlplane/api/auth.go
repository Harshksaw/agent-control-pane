package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/accounts"
	"github.com/Harshksaw/agent-control-pane/go/internal/controlplane/auth"
)

// The sign-in routes (design §4.1, §4.2, §6):
//
//	GET  /api/v1/auth/setup    {needed, signup}
//	POST /api/v1/auth/setup    {setup_token, email, password} → account, cookie
//	POST /api/v1/auth/signup   {email, password} → account, cookie (D-029)
//	POST /api/v1/auth/login    {email, password} → account, cookie
//	POST /api/v1/auth/logout   revoke the session, clear the cookie
//	GET  /api/v1/auth/me       the signed-in account

// maxAuthBody bounds an auth request body; a password is at most 256 bytes.
const maxAuthBody = 16 << 10

type accountJSON struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type setupStateJSON struct {
	Needed bool `json:"needed"`
	// Signup says whether anyone may create an account here.
	Signup bool `json:"signup"`
}

type setupRequest struct {
	SetupToken string `json:"setup_token"`
	Email      string `json:"email"`
	Password   string `json:"password"`
}

type signupRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (h *handlers) getSetup(w http.ResponseWriter, r *http.Request) {
	needed, err := h.Accounts.SetupNeeded(r.Context())
	if err != nil {
		h.internalError(w, "check setup", err)
		return
	}
	writeJSON(w, http.StatusOK, setupStateJSON{Needed: needed, Signup: h.Accounts.SignupOpen()})
}

func (h *handlers) setup(w http.ResponseWriter, r *http.Request) {
	var req setupRequest
	if !readJSON(w, r, &req) {
		return
	}
	a, s, err := h.Accounts.Setup(r.Context(), req.SetupToken, req.Email, req.Password)
	switch {
	case errors.Is(err, accounts.ErrSetupDone):
		problem(w, http.StatusConflict, "Conflict", err.Error())
	case errors.Is(err, accounts.ErrBadSetupToken):
		problem(w, http.StatusForbidden, "Forbidden", err.Error())
	case badInput(err):
		problem(w, http.StatusBadRequest, "Bad Request", err.Error())
	case err != nil:
		h.internalError(w, "setup", err)
	default:
		h.setSessionCookie(w, s)
		writeJSON(w, http.StatusOK, accountJSON{ID: a.ID, Email: a.Email})
	}
}

func (h *handlers) signup(w http.ResponseWriter, r *http.Request) {
	var req signupRequest
	if !readJSON(w, r, &req) {
		return
	}
	a, s, err := h.Accounts.Signup(r.Context(), req.Email, req.Password, clientIP(r))
	switch {
	case errors.Is(err, accounts.ErrSignupClosed):
		problem(w, http.StatusForbidden, "Forbidden", err.Error())
	case errors.Is(err, accounts.ErrEmailInUse):
		problem(w, http.StatusConflict, "Conflict", err.Error())
	case errors.Is(err, accounts.ErrSignupRateLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int(time.Hour.Seconds())))
		problem(w, http.StatusTooManyRequests, "Too Many Requests", err.Error())
	case badInput(err):
		problem(w, http.StatusBadRequest, "Bad Request", err.Error())
	case err != nil:
		h.internalError(w, "sign up", err)
	default:
		h.setSessionCookie(w, s)
		writeJSON(w, http.StatusOK, accountJSON{ID: a.ID, Email: a.Email})
	}
}

func (h *handlers) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !readJSON(w, r, &req) {
		return
	}
	a, s, err := h.Accounts.Login(r.Context(), req.Email, req.Password, clientIP(r))
	switch {
	case errors.Is(err, accounts.ErrInvalidCredentials):
		problem(w, http.StatusUnauthorized, "Unauthorized", err.Error())
	case errors.Is(err, accounts.ErrRateLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int((15 * time.Minute).Seconds())))
		problem(w, http.StatusTooManyRequests, "Too Many Requests", err.Error())
	case err != nil:
		h.internalError(w, "login", err)
	default:
		h.setSessionCookie(w, s)
		writeJSON(w, http.StatusOK, accountJSON{ID: a.ID, Email: a.Email})
	}
}

// logout revokes the caller's session if it has a live one, and clears the
// cookie either way, so signing out always leaves the browser signed out.
func (h *handlers) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.Accounts.Logout(r.Context(), sessionToken(r)); err != nil && !errors.Is(err, accounts.ErrUnauthenticated) {
		h.internalError(w, "logout", err)
		return
	}
	http.SetCookie(w, h.cookie("", -1, time.Time{}))
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) me(w http.ResponseWriter, r *http.Request) {
	a, _ := accounts.FromContext(r.Context())
	writeJSON(w, http.StatusOK, accountJSON{ID: a.ID, Email: a.Email})
}

func (h *handlers) setSessionCookie(w http.ResponseWriter, s accounts.Session) {
	http.SetCookie(w, h.cookie(s.Token, 0, s.ExpiresAt))
}

// cookie builds the session cookie: HttpOnly so page scripts never see it,
// SameSite=Lax so other sites cannot send it on a POST, Secure outside
// development. maxAge -1 deletes it.
func (h *handlers) cookie(value string, maxAge int, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name: SessionCookie, Value: value, Path: "/", Expires: expires, MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: h.SecureCookie,
	}
}

func badInput(err error) bool {
	return errors.Is(err, accounts.ErrInvalidEmail) ||
		errors.Is(err, auth.ErrPasswordTooShort) || errors.Is(err, auth.ErrPasswordTooLong)
}

// readJSON decodes a small JSON body into v, or writes a 400 and returns false.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return readJSONMax(w, r, v, maxAuthBody)
}

// readJSONMax is readJSON for a body of up to max bytes.
func readJSONMax(w http.ResponseWriter, r *http.Request, v any, max int64) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, max)).Decode(v); err != nil {
		problem(w, http.StatusBadRequest, "Bad Request", "request body must be a JSON object with the documented fields")
		return false
	}
	return true
}
