package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Login ist optional (web.login / MW_WEB_LOGIN, Standard aus). Ist er an und ein
// Passwort gesetzt (MW_WEB_PASSWORD), gibt es eine normale Anmeldeseite mit
// Sitzungs-Cookie – kein Browser-Popup (Basic Auth) mehr.

const (
	sessionCookie = "mw_session"
	sessionTTL    = 30 * 24 * time.Hour
)

// loginOn: Anmeldung nur, wenn eingeschaltet UND ein Passwort vorhanden ist.
func (s *Server) loginOn() bool {
	return s.cfg.Web.Login && s.cfg.Web.Password != ""
}

func (s *Server) webUser() string {
	if s.cfg.Web.User != "" {
		return s.cfg.Web.User
	}
	return "admin"
}

// sessionKey hängt am Passwort: Passwort ändern = alle Sitzungen ungültig.
// Ein interner Neustart (Einstellungen speichern) meldet niemanden ab.
func (s *Server) sessionKey() []byte {
	k := sha256.Sum256([]byte("media-watcher-session\x00" + s.webUser() + "\x00" + s.cfg.Web.Password))
	return k[:]
}

func (s *Server) sign(exp int64) string {
	m := hmac.New(sha256.New, s.sessionKey())
	m.Write([]byte(strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) validSession(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	expStr, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(s.sign(exp)))
}

func (s *Server) checkCreds(u, p string) bool {
	uOK := subtle.ConstantTimeCompare([]byte(u), []byte(s.webUser())) == 1
	pOK := subtle.ConstantTimeCompare([]byte(p), []byte(s.cfg.Web.Password)) == 1
	return uOK && pOK
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.loginOn() {
			next.ServeHTTP(w, r)
			return
		}
		switch r.URL.Path {
		case "/healthz", "/icon.png", "/login", "/logout":
			next.ServeHTTP(w, r)
			return
		}
		if s.validSession(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Skripte (curl -u) dürfen weiter Basic-Auth schicken – ohne Popup im Browser.
		if u, p, ok := r.BasicAuth(); ok && s.checkCreds(u, p) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		http.Error(w, "Anmeldung erforderlich", http.StatusUnauthorized)
	})
}

// safeNext lässt nur lokale Pfade zu (kein Weiterleiten auf fremde Seiten).
func safeNext(v string) string {
	if v == "" || !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.HasPrefix(v, "/\\") || v == "/login" {
		return "/"
	}
	return v
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if !s.loginOn() || s.validSession(r) {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	s.renderLogin(w, http.StatusOK, r.URL.Query().Get("next"), "", "")
}

func (s *Server) loginSubmit(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.FormValue("next"))
	if !s.loginOn() {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	u, p := strings.TrimSpace(r.FormValue("user")), r.FormValue("password")
	if !s.checkCreds(u, p) {
		s.log.Warn("Web-Anmeldung fehlgeschlagen", "user", u, "remote", r.RemoteAddr)
		time.Sleep(time.Second) // bremst Durchprobieren
		s.renderLogin(w, http.StatusUnauthorized, next, u, "Benutzer oder Passwort falsch.")
		return
	}
	exp := time.Now().Add(sessionTTL).Unix()
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: strconv.FormatInt(exp, 10) + "." + s.sign(exp), Path: "/",
		Expires: time.Unix(exp, 0), HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) renderLogin(w http.ResponseWriter, code int, next, user, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	data := map[string]any{"Next": next, "User": user, "Err": errMsg, "Version": shortVersion(s.version)}
	if err := s.tmpl.ExecuteTemplate(w, "login.html", data); err != nil {
		s.log.Error("Template", "err", err)
	}
}
