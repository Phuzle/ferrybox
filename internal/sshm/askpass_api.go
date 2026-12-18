package sshm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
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

// Routes implements daemon.Router.
//
//	GET  /v1/prompts               pending prompts (no answers)          socket only
//
// The listing is socket-only too for now: hosts, jobs and questions are
// not for any local process that can reach the loopback HTTP port (until
// the dashboard login, T-27, gates HTTP).
//
//	POST /v1/prompts/{id}/answer   answer one (AnswerRequest)            socket only
//	POST /v1/prompts/{id}/dismiss  skip one                              socket only
//	POST /v1/askpass               the helper asks (AskRequest)          socket only, peer checked
//	POST /v1/askpass/{id}/wait     the helper waits (WaitRequest)        socket only, peer checked
//
// The askpass routes answer only a client whose parent is an ssh the
// daemon registered (or a hop under one), from the socket's peer pid;
// anything else gets 403.
func (a *Askpass) Routes() []api.Route {
	sock := func(pattern string, h http.HandlerFunc) api.Route {
		return api.Route{Pattern: pattern, Handler: h, SocketOnly: true}
	}
	return []api.Route{
		sock("GET /v1/prompts", a.handleList),
		sock("POST /v1/prompts/{id}/answer", a.handleAnswer),
		sock("POST /v1/prompts/{id}/dismiss", a.handleDismiss),
		sock("POST /v1/askpass", a.handleAsk),
		sock("POST /v1/askpass/{id}/wait", a.handleWait),
	}
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad request body: %w", err)
	}
	return nil
}

func (a *Askpass) handleList(w http.ResponseWriter, r *http.Request) {
	ps := a.Prompts()
	if ps == nil {
		ps = []PromptView{}
	}
	writeAPI(w, http.StatusOK, PromptsResponse{Prompts: ps})
}

func promptErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNoPrompt):
		apiError(w, http.StatusNotFound, err)
	case errors.Is(err, errNotStarted):
		apiError(w, http.StatusServiceUnavailable, err)
	case errors.Is(err, ErrNotOurSSH):
		apiError(w, http.StatusForbidden, err)
	default:
		apiError(w, http.StatusBadRequest, err)
	}
}

func (a *Askpass) handleAnswer(w http.ResponseWriter, r *http.Request) {
	var req AnswerRequest
	if err := readJSON(r, &req); err != nil {
		apiError(w, http.StatusBadRequest, err)
		return
	}
	ans := []byte(req.Answer)
	err := a.Answer(r.PathValue("id"), ans, req.Save)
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
	if err := a.Dismiss(r.PathValue("id")); err != nil {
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
