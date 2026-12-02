package account

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	sessionCookie   = "foedus_session"
	sessionLifetime = 30 * 24 * time.Hour
)

func mac(key, purpose, payload string) []byte {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(purpose + "|" + payload))
	return h.Sum(nil)
}

// signSession returns a cookie value carrying the user id and an expiry,
// HMAC-signed under key.
func signSession(key string, userID int64, expires time.Time) string {
	payload := fmt.Sprintf("%d.%d", userID, expires.Unix())
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac(key, "session", payload))
}

// verifySession returns the user id in a session cookie value whose signature
// matches and whose expiry has not passed.
func verifySession(key, value string, now time.Time) (int64, bool) {
	p, sig, ok := strings.Cut(value, ".")
	if !ok {
		return 0, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(p)
	if err != nil {
		return 0, false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return 0, false
	}
	if !hmac.Equal(got, mac(key, "session", string(payload))) {
		return 0, false
	}
	idText, expText, ok := strings.Cut(string(payload), ".")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		return 0, false
	}
	exp, err := strconv.ParseInt(expText, 10, 64)
	if err != nil || !now.Before(time.Unix(exp, 0)) {
		return 0, false
	}
	return id, true
}

func sessionCookieFor(key string, userID int64, now time.Time) *http.Cookie {
	exp := now.Add(sessionLifetime)
	return &http.Cookie{
		Name:     sessionCookie,
		Value:    signSession(key, userID, exp),
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(sessionLifetime.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
}

func clearCookie(name, path string) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     path,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
}
