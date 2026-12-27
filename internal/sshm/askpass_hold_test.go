package sshm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A question that ferrybox asks for itself.
func TestAskpassHold(t *testing.T) {
	e := startAskpass(t, time.Hour)
	if err := SavePassword(e.st, "web", []byte("saved")); err != nil {
		t.Fatal(err)
	}
	type said struct {
		answer string
		err    error
	}
	ask := func(ctx context.Context, wait time.Duration) (PromptView, chan said) {
		t.Helper()
		shown, out := make(chan PromptView, 1), make(chan said, 1)
		go func() {
			b, err := e.a.Hold(ctx, "web", "monitoring", "sudo asks\nfor \x1b[1mana", wait, func(p PromptView) { shown <- p })
			out <- said{string(b), err}
		}()
		select {
		case p := <-shown:
			return p, out
		case r := <-out:
			t.Fatalf("ended at once: %+v", r)
		}
		return PromptView{}, nil
	}

	p, out := ask(context.Background(), time.Minute)
	if p.Kind != KindPassword || p.State != StatePending || strings.ContainsAny(p.Text, "\n\x1b") {
		t.Errorf("shown: %+v", p)
	}
	if list := e.a.Prompts(); len(list) != 1 || list[0].ID != p.ID {
		t.Errorf("prompts: %+v", list)
	}
	if err := e.a.Answer(p.ID, []byte("new"), true); err == nil {
		t.Error("it could be saved")
	}
	if err := e.a.Answer(p.ID, []byte("right"), false); err != nil {
		t.Fatal(err)
	}
	if r := <-out; r.err != nil || r.answer != "right" {
		t.Errorf("answered: %+v", r)
	}
	if pw, _ := e.st.Get(passwordID("web")); string(pw) != "saved" {
		t.Errorf("the saved password is %q", pw)
	}

	p, out = ask(context.Background(), time.Minute)
	if err := e.a.Dismiss(p.ID); err != nil {
		t.Fatal(err)
	}
	if r := <-out; !errors.Is(r.err, ErrDismissed) {
		t.Errorf("dismissed: %+v", r)
	}
	// The next one is asked all the same, and so is ssh's own.
	ctx, cancel := context.WithCancel(context.Background())
	_, out = ask(ctx, time.Minute)
	pid, _ := e.register("web", "x")
	if r, err := e.a.Ask(pid, true, AskRequest{Prompt: "Password: "}); err != nil || r.State != StatePending {
		t.Errorf("ssh's question after a dismissal of ferrybox's: %+v, %v", r, err)
	}
	cancel()
	if r := <-out; !errors.Is(r.err, context.Canceled) {
		t.Errorf("cancelled: %+v", r)
	}
	_, out = ask(context.Background(), 10*time.Millisecond)
	if r := <-out; !errors.Is(r.err, ErrExpired) {
		t.Errorf("expired: %+v", r)
	}
	if n := len(e.a.Prompts()); n != 1 { // ssh's
		t.Errorf("%d prompts are left", n)
	}
}
