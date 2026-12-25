package sshm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
)

// PromptsResponse is the answer to GET /v1/prompts.
type PromptsResponse struct {
	Prompts []PromptView `json:"prompts"`
}

// AnswerRequest is the body of POST /v1/prompts/{id}/answer.
type AnswerRequest struct {
	Answer string `json:"answer"`
	// Save also saves a password for the host.
	Save bool `json:"save,omitempty"`
}

// WaitRequest is the body of POST /v1/askpass/{id}/wait.
type WaitRequest struct {
	Token string `json:"token"`
}

// waitMax is how long one wait request is held open; the helper asks again.
var waitMax = 25 * time.Second

// DashboardWindow is how long after it was asked the dashboard can see,
// answer or dismiss a prompt (@shivam, 2026-12-19: prompts expire after
// 2 min there). The prompt itself stays held for HoldFor: past the window
// only the CLI (`ferrybox prompts answer`) answers it.
const DashboardWindow = 2 * time.Minute

// Errors of the dashboard's prompt rules (HTTP only).
var (
	errNotSameOrigin    = errors.New("prompts are answered only from the dashboard's own page")
	errDashboardKind    = cli.Error("the dashboard answers password prompts only: answer this one with `%[1]s prompts answer`")
	errDashboardExpired = cli.Error("this prompt was asked more than 2 minutes ago, so the dashboard no longer answers it: use `%[1]s prompts answer`")
	errDashboardSave    = cli.Error("the dashboard never saves a password: use `%[1]s prompts answer -save` to save one")
)

// Routes implements daemon.Router.
//
//	GET  /v1/prompts               pending prompts (no answers)          socket; HTTP
//	POST /v1/prompts/{id}/answer   answer one (AnswerRequest)            socket; HTTP
//	POST /v1/prompts/{id}/dismiss  skip one                              socket; HTTP
//
// On HTTP (the dashboard, behind its session and api.ForHTTP) the prompt
// routes follow @shivam's rules of 2026-12-19:
//
//   - only prompts asked in the last DashboardWindow are listed, answered
//     or dismissed (their expires is capped to it);
//
//   - answer and dismiss need a same-origin request (Sec-Fetch-Site:
//     same-origin, or an Origin naming the request's own host), stricter
//     than ForHTTP, which lets requests without either through;
//
//   - only password prompts are answered (host keys, passphrases, codes:
//     the CLI), and never saved: the password goes once to the waiting ssh
//     and is not stored, logged, echoed or put in a notification.
//
//     POST /v1/askpass               the helper asks (AskRequest)          socket only, peer checked
//     POST /v1/askpass/{id}/wait     the helper waits (WaitRequest)        socket only, peer checked
//
// The askpass routes answer only a client whose parent is an ssh the
// daemon registered (or a hop under one), from the socket's peer pid;
// anything else gets 403.
func (a *Askpass) Routes() []api.Route {
	sock := func(pattern string, h http.HandlerFunc) api.Route {
		return api.Route{Pattern: pattern, Handler: h, SocketOnly: true}
	}
	both := func(pattern string, h http.HandlerFunc) api.Route {
		return api.Route{Pattern: pattern, Handler: h}
	}
	return []api.Route{
		both("GET /v1/prompts", a.handleList),
		both("POST /v1/prompts/{id}/answer", a.handleAnswer),
		both("POST /v1/prompts/{id}/dismiss", a.handleDismiss),
		sock("POST /v1/askpass", a.handleAsk),
		sock("POST /v1/askpass/{id}/wait", a.handleWait),
	}
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		// The decoder's message can quote the body, which may hold a
		// password (an answer): say only that it is not the right JSON.
		return errors.New("bad request body: not the JSON this route takes (at most 64 KiB, no unknown fields)")
	}
	return nil
}

func (a *Askpass) handleList(w http.ResponseWriter, r *http.Request) {
	ps := a.Prompts()
	if api.ViaHTTP(r.Context()) {
		ps = dashboardPrompts(ps, a.now())
	}
	if ps == nil {
		ps = []PromptView{}
	}
	writeAPI(w, http.StatusOK, PromptsResponse{Prompts: ps})
}

// dashboardPrompts keeps the prompts asked within DashboardWindow of now,
// with expires capped to the window's end.
func dashboardPrompts(ps []PromptView, now time.Time) []PromptView {
	var out []PromptView
	for _, p := range ps {
		end := p.Created.Add(DashboardWindow)
		if !now.Before(end) {
			continue
		}
		if p.Expires.After(end) {
			p.Expires = end
		}
		out = append(out, p)
	}
	return out
}

// sameOrigin reports whether a browser sent r from the dashboard's own
// page: Sec-Fetch-Site says same-origin, or (a browser without it) Origin
// names r's own host. A request with neither is refused.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "":
	default:
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// dashboardRules is the check the dashboard's answer and dismiss make on a
// prompt (nil on the socket). password says only password prompts pass.
func (a *Askpass) dashboardRules(r *http.Request, password bool) (func(PromptView) error, error) {
	if !api.ViaHTTP(r.Context()) {
		return nil, nil
	}
	if !sameOrigin(r) {
		return nil, errNotSameOrigin
	}
	now := a.now()
	return func(p PromptView) error {
		if password && p.Kind != KindPassword {
			return errDashboardKind
		}
		if !now.Before(p.Created.Add(DashboardWindow)) {
			return errDashboardExpired
		}
		return nil
	}, nil
}

func promptErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNoPrompt):
		apiError(w, http.StatusNotFound, err)
	case errors.Is(err, errNotStarted):
		apiError(w, http.StatusServiceUnavailable, err)
	case errors.Is(err, ErrNotOurSSH), errors.Is(err, errNotSameOrigin), errors.Is(err, errDashboardKind):
		apiError(w, http.StatusForbidden, err)
	case errors.Is(err, errDashboardExpired):
		apiError(w, http.StatusGone, err)
	default:
		apiError(w, http.StatusBadRequest, err)
	}
}

func (a *Askpass) handleAnswer(w http.ResponseWriter, r *http.Request) {
	allow, err := a.dashboardRules(r, true)
	if err != nil {
		promptErr(w, err)
		return
	}
	var req AnswerRequest
	if err := readJSON(r, &req); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	if allow != nil && req.Save {
		promptErr(w, errDashboardSave)
		return
	}
	ans := []byte(req.Answer)
	err = a.answer(r.PathValue("id"), ans, req.Save, allow)
	for i := range ans {
		ans[i] = 0
	}
	if err != nil {
		promptErr(w, err)
		return
	}
	writeAPI(w, http.StatusOK, map[string]string{"state": StateAnswered})
}

func (a *Askpass) handleDismiss(w http.ResponseWriter, r *http.Request) {
	allow, err := a.dashboardRules(r, false)
	if err != nil {
		promptErr(w, err)
		return
	}
	if err := a.dismiss(r.PathValue("id"), allow); err != nil {
		promptErr(w, err)
		return
	}
	writeAPI(w, http.StatusOK, map[string]string{"state": StateDismissed})
}

// caller finds the registered ssh behind the request's socket peer, or
// answers 403.
func (a *Askpass) caller(w http.ResponseWriter, r *http.Request) (int, bool, bool) {
	c, accepted := api.Conn(r.Context())
	if c == nil {
		apiError(w, http.StatusForbidden, ErrNotOurSSH)
		return 0, false, false
	}
	pid, direct, err := a.whoAsks(c, accepted)
	if err != nil {
		a.mu.Lock()
		log := a.log
		a.mu.Unlock()
		if log != nil {
			log.Warn("askpass: refused a client", "err", err)
		}
		if !errors.Is(err, ErrNotOurSSH) {
			err = fmt.Errorf("%w: %v", ErrNotOurSSH, err)
		}
		apiError(w, http.StatusForbidden, err)
		return 0, false, false
	}
	return pid, direct, true
}

func (a *Askpass) handleAsk(w http.ResponseWriter, r *http.Request) {
	var req AskRequest
	if err := readJSON(r, &req); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	pid, direct, ok := a.caller(w, r)
	if !ok {
		return
	}
	res, err := a.Ask(pid, direct, req)
	if err != nil {
		promptErr(w, err)
		return
	}
	writeAPI(w, http.StatusOK, res)
}

func (a *Askpass) handleWait(w http.ResponseWriter, r *http.Request) {
	var req WaitRequest
	if err := readJSON(r, &req); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	if _, _, ok := a.caller(w, r); !ok {
		return
	}
	res, err := a.Wait(r.Context(), r.PathValue("id"), req.Token, waitMax)
	if err != nil {
		promptErr(w, err)
		return
	}
	writeAPI(w, http.StatusOK, res)
}

// RunAskpassHelper is ferrybox run by ssh as SSH_ASKPASS (FERRYBOX_ASKPASS
// is set): args is the prompt text. It asks the daemon on the socket in
// FERRYBOX_ASKPASS_SOCKET and waits (as long as the prompt is held). The
// daemon answers only when this process's parent is an ssh it runs. An
// answer goes to stdout for ssh (a confirm question is answered by the exit
// status); anything else exits 1, which ssh takes as "cancelled".
func RunAskpassHelper(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	sock := getenv(AskpassSocketEnv)
	if sock == "" {
		fmt.Fprintln(stderr, "ferrybox askpass: "+AskpassSocketEnv+" is not set")
		return 1
	}
	c := api.NewSocketClient(sock)
	// Which host and job this is, the daemon knows from the ssh it started
	// (found from this process on the socket); it is not ours to say.
	req := AskRequest{Prompt: strings.Join(args, " "), SSHPrompt: getenv("SSH_ASKPASS_PROMPT")}
	var res AskResponse
	ask := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return c.Do(ctx, http.MethodPost, "/v1/askpass", req, &res)
	}
	if err := ask(); err != nil {
		fmt.Fprintf(stderr, "ferrybox askpass: %v\n", err)
		return 1
	}
	for failures := 0; res.State == StatePending; {
		id, token := res.ID, res.Token
		ctx, cancel := context.WithTimeout(context.Background(), waitMax+30*time.Second)
		err := c.Do(ctx, http.MethodPost, "/v1/askpass/"+id+"/wait", WaitRequest{Token: token}, &res)
		cancel()
		if err != nil {
			// The daemon may be restarting; give up after a few tries.
			if failures++; failures > 5 {
				fmt.Fprintf(stderr, "ferrybox askpass: %v\n", err)
				return 1
			}
			time.Sleep(time.Second)
			res = AskResponse{ID: id, Token: token, State: StatePending}
			continue
		}
		failures = 0
		if res.State == StatePending {
			res.ID, res.Token = id, token
		}
	}
	if res.State != StateAnswered {
		fmt.Fprintf(stderr, "ferrybox askpass: the prompt was %s\n", res.State)
		return 1
	}
	switch {
	case req.SSHPrompt == "none":
		return 0
	case res.Kind == KindConfirm:
		if res.Answer == "yes" {
			return 0
		}
		return 1
	}
	fmt.Fprintln(stdout, res.Answer)
	return 0
}
