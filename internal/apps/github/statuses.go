package github

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/code"
)

const statusTries = 3

// ended sets a commit status for a deployment of a commit that came through
// the App. It never holds anything up, and its failure changes nothing.
func (s *Service) ended(d apps.Deployment) {
	state, text := statusOf(d)
	if state == "" || s.stop.Err() != nil {
		return
	}
	s.wg.Go(func() {
		for try := 1; ; try++ {
			err := s.setStatus(s.stop, d, state, text)
			if err == nil || s.stop.Err() != nil {
				return
			}
			if try == statusTries {
				s.log.Warn("apps: commit status", "app", d.App, "environment", d.Environment, "error", err)
				return
			}
			select {
			case <-s.stop.Done():
				return
			case <-time.After(s.retry * time.Duration(try)):
			}
		}
	})
}

// statusOf says how a deployment went, without naming the host. "" says
// nothing: a person stopped it, or nobody knows how it went.
func statusOf(d apps.Deployment) (state, text string) {
	switch {
	case d.Code == apps.CodeByUser, d.Code == apps.CodeReplaced:
		return "", ""
	case d.State == apps.StateLive:
		return "success", fmt.Sprintf("Version %d is live", d.To)
	case d.State == apps.StateWentBack:
		return "failure", fmt.Sprintf("Version %d did not work: went back to version %d", d.To, d.From)
	case d.State == apps.StateStopped:
		return "failure", fmt.Sprintf("Version %d was not deployed", d.To)
	case d.State == apps.StateBroken:
		return "failure", fmt.Sprintf("Version %d did not work, and going back failed", d.To)
	}
	return "", ""
}

func (s *Service) setStatus(ctx context.Context, d apps.Deployment, state, text string) error {
	st := s.Apps.Store()
	env, err := st.EnvironmentID(ctx, d.App, d.Environment)
	if err != nil {
		return err
	}
	v, err := st.Version(ctx, env, d.To)
	if err != nil {
		return err
	}
	// The version's own source: the app may have another one by now.
	from := v.From
	if from.Source.Kind != apps.SourceCode || from.Source.Via != apps.ViaApp || !code.IsCommit(from.Revision) {
		return nil
	}
	token, _, err := s.repo(ctx, from.Source.Repo, "statuses", "write")
	if err != nil {
		return err
	}
	return s.ask(ctx, http.MethodPost, "/repos/"+from.Source.Repo+"/statuses/"+from.Revision, token,
		map[string]string{"state": state, "context": "ferrybox/" + d.App + "/" + d.Environment, "description": text}, nil)
}
