package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/CreditsCommunity/bridge/relayer/internal/control"
)

const (
	planLife = 10 * time.Minute
	maxPlans = 16 // of one session
)

// planned is what the console keeps of a plan of this session: never the plan the browser holds.
type planned struct {
	kind      string
	expiresAt time.Time
	// typed is what the operator has to type, "" for nothing; signed says that the plan needs the wallet's signature.
	typed  string
	signed bool
}

func (s *Server) routes(mux *http.ServeMux) {
	static, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err) // the directory is embedded
	}
	for _, name := range []string{"console.css", "console.js"} {
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, static, name)
		})
	}
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { s.loginPage(w, http.StatusOK, "") })
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	for path, page := range map[string]string{"/{$}": "dashboard", "/channels": "channels",
		"/governance": "governance", "/pause": "pause", "/cs": "cs", "/exit": "exit"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			x := s.sessionOf(r)
			if x == nil {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			challenge := r.Header.Get(challengeHeader)
			if !isNonce(challenge) {
				s.page(w, r, page)
				return
			}
			out := &buffered{ResponseWriter: w, status: http.StatusOK}
			s.page(out, r, page)
			w.Header().Set(proofHeader, s.proofs(x, r.URL.Path, challenge, out.body.Bytes()))
			out.send()
		})
	}
	mux.HandleFunc("POST /api/prepare", s.guarded(s.prepare))
	mux.HandleFunc("POST /api/execute", s.guarded(s.execute))
	mux.HandleFunc("POST /api/pending", s.guarded(s.readAgain))
}

// login takes the token from the form. console.js asks for the answer as JSON and gets the tab's secret in it; a
// form sent by a browser without script gets the cookie only, and so the pages read-only.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "not from this console", http.StatusForbidden)
		return
	}
	tab := r.Header.Get("Accept") == "application/json"
	fail := func(status int, why string) {
		if tab {
			refuse(w, status, why)
		} else {
			s.loginPage(w, status, why)
		}
	}
	held := s.sessionOf(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	in, ok, err := s.signIn(r.PostFormValue("token"), held, tab)
	switch {
	case errors.Is(err, errLimited):
		s.failed()
		fail(http.StatusTooManyRequests, err.Error())
	case err != nil:
		fail(http.StatusInternalServerError, "the token file cannot be read: see the relayer's log")
	case !ok:
		s.failed()
		fail(http.StatusUnauthorized, "that is not the token")
	default:
		s.Log.Info("console: signed in")
		if in.id != "" {
			http.SetCookie(w, &http.Cookie{Name: cookieName(r), Value: in.id, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLife / time.Second)})
		}
		if tab {
			answer(w, http.StatusOK, map[string]string{"Secret": in.secret})
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

// failed logs the wrong tokens, at most a line a minute with how many there were: a local program must not fill the
// disk.
func (s *Server) failed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unlogged++
	if now := s.clk.Now(); s.logged.IsZero() || now.Sub(s.logged).Abs() >= failureWindow {
		s.Log.Warn("console: failed sign-in attempts", "failures", s.unlogged)
		s.logged, s.unlogged = now, 0
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.signedBy(w, r, maxFormBody, func(w http.ResponseWriter, x *session) {
		s.signOut(x)
		http.SetCookie(w, &http.Cookie{Name: cookieName(r), Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, MaxAge: -1})
		w.WriteHeader(http.StatusNoContent)
	})
}

// buffered holds an answer until it is signed.
type buffered struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (b *buffered) WriteHeader(status int)      { b.status = status }
func (b *buffered) Write(p []byte) (int, error) { return b.body.Write(p) }

func (b *buffered) send() {
	b.ResponseWriter.WriteHeader(b.status)
	b.ResponseWriter.Write(b.body.Bytes()) //nolint:errcheck // a browser that left
}

// signedBy runs f for a request of a page of this console, with a session and signed by one of its tabs, and signs
// what f answers. A request that a tab signed and that is refused (signer) is answered with a signed refusal; any
// other refusal here cannot be signed, as no secret is known for it. The body of the request is read whole, as its digest is in the proof.
func (s *Server) signedBy(w http.ResponseWriter, r *http.Request, limit int64,
	f func(http.ResponseWriter, *session)) {
	if !sameOrigin(r) {
		refuse(w, http.StatusForbidden, "not from this console")
		return
	}
	x := s.sessionOf(r)
	if x == nil {
		refuse(w, http.StatusUnauthorized, "signed out: sign in again")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		refuse(w, http.StatusBadRequest, "not a request of this console")
		return
	}
	key, refused := s.signer(x, r, body)
	if key == nil {
		refuse(w, http.StatusForbidden, "this tab has not signed in, or not for a while: give the token again")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	out := &buffered{ResponseWriter: w, status: http.StatusOK}
	switch refused {
	case "":
		f(out, x)
	case refusedIdle: // the secret is ended: the page drops it and links to the sign-in
		answer(out, http.StatusForbidden, map[string]any{"Error": refused, "SignIn": true})
	default:
		refuse(out, http.StatusForbidden, refused)
	}
	w.Header().Set(proofHeader, proof(key, "response", r.Header.Get(nonceHeader), strconv.Itoa(out.status),
		digest(out.body.Bytes())))
	out.send()
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck // a browser that left
}

func refuse(w http.ResponseWriter, status int, why string) {
	answer(w, status, map[string]string{"Error": why})
}

// guarded lets through a change of JSON (signedBy).
func (s *Server) guarded(f func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.signedBy(w, r, maxBody, func(w http.ResponseWriter, x *session) {
			if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/json" {
				refuse(w, http.StatusUnsupportedMediaType, "JSON only")
				return
			}
			f(w, r, x)
		})
	}
}

// decode reads one JSON value without unknown members: a plan sent back by the browser is one.
func decode(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return errors.New("not a request of this console")
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("not a request of this console")
	}
	return nil
}

// busy takes one of the places of the operations. The hold of the wallet and its release need none, though their
// prepare waits for the relayer's cycle, as any does.
func (s *Server) busy(kind string) (free func(), ok bool) {
	if kind == "wallet-hold" || kind == "wallet-release" {
		return func() {}, true
	}
	select {
	case s.operations <- struct{}{}:
		return func() { <-s.operations }, true
	default:
		return nil, false
	}
}

const busyText = "other operations are still running: try again when they have ended"

func (s *Server) prepare(w http.ResponseWriter, r *http.Request, x *session) {
	var in struct {
		Kind   string
		Fields map[string]string
		Files  map[string][]byte
	}
	if err := decode(r, &in); err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	op, err := OpOf(in.Kind, in.Fields, in.Files)
	if err != nil {
		refuse(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	free, ok := s.busy(op.Kind)
	if !ok {
		refuse(w, http.StatusServiceUnavailable, busyText)
		return
	}
	defer free()
	plan, err := s.api.Prepare(r.Context(), op)
	if err != nil {
		refuse(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if op.Kind == "why" { // it explains; there is nothing to run
		plan.ID = ""
	} else {
		p := planned{kind: op.Kind, expiresAt: s.clk.Now().Add(planLife), signed: plan.TypedData != nil}
		if t := time.UnixMilli(plan.ExpiresAtMs); plan.ExpiresAtMs != 0 && t.Before(p.expiresAt) {
			p.expiresAt = t
		}
		if op.Kind == "accept-incident" {
			p.typed = strconv.FormatUint(op.ID, 10)
		}
		s.keep(x, plan.ID, p)
	}
	// the number to type goes as text: a browser rounds a number above 2^53
	out := struct {
		control.Plan
		Typed string `json:",omitempty"`
	}{Plan: plan}
	if op.Kind == "accept-incident" {
		out.Typed = strconv.FormatUint(op.ID, 10)
	}
	s.Log.Info("console: prepared", "operation", op.Kind)
	answer(w, http.StatusOK, out)
}

// readAgain is the button "Read again (paid)": the one way the console reads what is pending.
func (s *Server) readAgain(w http.ResponseWriter, r *http.Request, _ *session) {
	var in struct{}
	if err := decode(r, &in); err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	if wait := s.readPaid(r.Context()); wait > 0 {
		refuse(w, http.StatusTooManyRequests, "a paid read at most once in 10 minutes: the next in "+
			wait.Round(time.Second).String())
		return
	}
	answer(w, http.StatusOK, struct{}{})
}

func (s *Server) keep(x *session, id string, p planned) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, oldest := s.clk.Now(), ""
	for k, q := range x.plans {
		if !now.Before(q.expiresAt) {
			delete(x.plans, k)
		} else if oldest == "" || q.expiresAt.Before(x.plans[oldest].expiresAt) {
			oldest = k
		}
	}
	if len(x.plans) >= maxPlans {
		delete(x.plans, oldest)
	}
	x.plans[id] = p
}

// take gives the plan id of this session once, when what it needs from the operator is there; else it stays.
func (s *Server) take(x *session, id, typed string, sig []byte) (planned, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := x.plans[id]
	switch {
	case !ok:
		return p, errors.New("no such plan of this session, or it was executed already: prepare it again")
	case !s.clk.Now().Before(p.expiresAt):
		delete(x.plans, id)
		return p, errors.New("the plan expired: prepare it again")
	case p.typed != "" && typed != p.typed:
		return p, errors.New("not confirmed: type the id " + p.typed)
	case p.signed && len(sig) != 65:
		return p, errors.New("this needs the signature of the Polygon wallet: 65 bytes in 0x hex")
	}
	delete(x.plans, id)
	return p, nil
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request, x *session) {
	var in struct{ PlanID, WalletSig, Typed string }
	if err := decode(r, &in); err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	var sig []byte
	if in.WalletSig != "" {
		var err error
		if sig, err = hexutil.Decode(in.WalletSig); err != nil || len(sig) != 65 {
			refuse(w, http.StatusUnprocessableEntity, "a signature is 65 bytes in 0x hex")
			return
		}
	}
	s.mu.Lock()
	kind := x.plans[in.PlanID].kind
	s.mu.Unlock()
	free, ok := s.busy(kind)
	if !ok {
		refuse(w, http.StatusServiceUnavailable, busyText)
		return
	}
	defer free()
	p, err := s.take(x, in.PlanID, in.Typed, sig)
	if err != nil {
		refuse(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.Log.Info("console: confirmed, executing", "operation", p.kind)
	// what was confirmed runs to its end although the browser goes away
	res, err := s.api.Execute(context.WithoutCancel(r.Context()), in.PlanID, sig)
	s.forget()
	if err != nil {
		s.Log.Warn("console: not executed", "operation", p.kind, "error", err)
		refuse(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.logResult(p.kind, res)
	answer(w, http.StatusOK, res)
}

func (s *Server) logResult(kind string, res control.Result) {
	for _, c := range res.Sent {
		s.Log.Info("console: executed", "operation", kind, "call", c.Contract+"."+c.Method, "outcome", c.Outcome)
	}
}
