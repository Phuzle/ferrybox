package templates

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Filled is a template with its answers: the inputs of the app's first
// version, its first variables, and the answers to keep with the app.
type Filled struct {
	Inputs apps.Inputs
	// Variables are every question that is not written into the compose
	// file, secret ones marked so: they go to the environment's variables
	// (secret values to the secret store, never the database).
	Variables []apps.VariableChange
	// Answers are for SourceRef.Answers: what was asked and is no secret
	// and not made up. A later version of the app needs only these.
	Answers map[string]string
}

// ErrNotFound: no template of that name (or no such app or environment:
// the store's own). The routes answer it with 404.
var ErrNotFound = apps.ErrNotFound

// MaxValue is the longest answer, as the longest value ferrybox writes into
// .env.
const MaxValue = 64 << 10

var (
	// imagePattern is an image reference as the registry grammar has it,
	// with an optional tag and digest; nothing else can be in it.
	imagePattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:\.[a-z0-9]+(?:-+[a-z0-9]+)*)*(?::[0-9]{1,5})?(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[0-9a-f]{64})?$`)
	pathPattern  = regexp.MustCompile(`^/[A-Za-z0-9._~/%-]{0,200}$`)
	madeUpChars  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	madeUpGiven  = regexp.MustCompile(`^[A-Za-z0-9]{16,128}$`)
)

// checkValue says why a value can't go into .env unchanged. It is the
// rule of internal/apps' .env writer (part 4): in single quotes, docker
// compose reads everything as it is except \', so a backslash right before
// a quote or at the end can't be written.
func checkValue(v string) error {
	switch {
	case len(v) > MaxValue:
		return fmt.Errorf("it is longer than %d KB", MaxValue>>10)
	case strings.ContainsRune(v, 0):
		return errors.New("it holds a NUL byte")
	case strings.Contains(v, `\'`):
		return errors.New(`it has a backslash right before a quote (\'), which docker compose can't read back`)
	case strings.HasSuffix(v, `\`):
		return errors.New("it ends in a backslash, which docker compose can't read back")
	}
	return nil
}

// check says why v can't be the answer, and gives it as it is used.
func (q Question) check(v string) (string, error) {
	if err := checkValue(v); err != nil {
		return "", err
	}
	switch q.Type {
	case TypeImage:
		if !imagePattern.MatchString(v) {
			return "", fmt.Errorf("%q is not an image: write it like ghcr.io/example/shop:1.4", v)
		}
	case TypePort:
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != v {
			return "", fmt.Errorf("%q is not a port: a number from 1 to 65535", v)
		}
	case TypePath:
		if !pathPattern.MatchString(v) {
			return "", fmt.Errorf("%q is not a path: it starts with / and has letters, digits and . _ ~ %% - / only", v)
		}
	}
	if q.MadeUp && !madeUpGiven.MatchString(v) {
		return "", errors.New("give 16 to 128 letters and digits, or leave it empty and ferrybox makes one")
	}
	return v, nil
}

// Fill gives a new app's inputs, variables and answers to keep. answers
// are by question name; a question without an answer takes its default,
// a made-up one gets a new value from random (crypto/rand if nil).
// An answer to no question is refused.
func (t Template) Fill(answers map[string]string, random io.Reader) (Filled, error) {
	if random == nil {
		random = rand.Reader
	}
	known := map[string]bool{}
	for _, q := range t.Questions {
		known[q.Name] = true
	}
	for name := range answers {
		if !known[name] {
			return Filled{}, fmt.Errorf("the template %s asks nothing called %s", t.Name, name)
		}
	}
	f := Filled{Answers: map[string]string{}}
	typed := map[string]string{}
	for _, q := range t.Questions {
		v, given := answers[q.Name]
		switch {
		case given && v != "":
		case q.MadeUp:
			var err error
			if v, err = madeUp(random, q.Length); err != nil {
				return Filled{}, err
			}
		case q.Default != "":
			v = q.Default
		default:
			return Filled{}, fmt.Errorf("%s is needed", q.Label)
		}
		v, err := q.check(v)
		if err != nil {
			return Filled{}, fmt.Errorf("%s: %w", q.Label, err)
		}
		for _, no := range q.Not {
			if strings.EqualFold(v, no) {
				return Filled{}, fmt.Errorf("%s can't be %s", q.Label, v)
			}
		}
		if q.Type != "" {
			typed[q.Name] = v
		} else {
			f.Variables = append(f.Variables, apps.VariableChange{Name: q.Name, Value: v, Secret: q.Secret})
		}
		if !q.Secret && !q.MadeUp {
			f.Answers[q.Name] = v
		}
	}
	in, err := t.inputs(typed)
	if err != nil {
		return Filled{}, err
	}
	f.Inputs = in
	return f, nil
}

// Inputs gives a version's inputs from the answers kept with the app (only
// the questions written into the compose file matter here: the others are
// the app's variables by now).
func (t Template) Inputs(answers map[string]string) (apps.Inputs, error) {
	typed := map[string]string{}
	for _, q := range t.Questions {
		if q.Type == "" {
			continue
		}
		v := answers[q.Name]
		if v == "" {
			v = q.Default
		}
		if v == "" {
			return apps.Inputs{}, fmt.Errorf("%s is needed", q.Label)
		}
		v, err := q.check(v)
		if err != nil {
			return apps.Inputs{}, fmt.Errorf("%s: %w", q.Label, err)
		}
		typed[q.Name] = v
	}
	return t.inputs(typed)
}

// inputs writes the typed answers into the compose file. Each one has
// passed its pattern, which allows no quote, backslash, space, line break
// or $: it can't end the JSON string it goes into, nor start a new ${…}.
func (t Template) inputs(typed map[string]string) (apps.Inputs, error) {
	compose := placeholder.ReplaceAllStringFunc(t.Compose, func(m string) string {
		if v, ok := typed[m[2:len(m)-1]]; ok {
			return v
		}
		return m
	})
	in := apps.Inputs{Compose: compose, Revision: t.Revision}
	for _, svc := range t.Services {
		if p := t.spec.Services[svc.Name].PortFrom; p != "" {
			svc.Port, _ = strconv.Atoi(typed[p])
		}
		in.Services = append(in.Services, svc)
		image := t.model.Services[svc.Name].Image
		image = placeholder.ReplaceAllStringFunc(image, func(m string) string { return typed[m[2:len(m)-1]] })
		pin := apps.ImagePin{Service: svc.Name, Ref: image}
		if ref, digest, ok := strings.Cut(image, "@"); ok {
			pin.Ref, pin.Digest = ref, digest
		}
		in.Images = append(in.Images, pin)
	}
	return in, nil
}

// madeUp is a new value of n letters and digits (32 if n is 0).
func madeUp(random io.Reader, n int) (string, error) {
	if n == 0 {
		n = 32
	}
	out := make([]byte, 0, n)
	buf := make([]byte, 64)
	for len(out) < n {
		if _, err := io.ReadFull(random, buf); err != nil {
			return "", fmt.Errorf("no random bytes: %w", err)
		}
		for _, b := range buf {
			// 62 * 4 = 248: bytes from 248 up are dropped, so each
			// character is as likely as any other.
			if b < 248 && len(out) < n {
				out = append(out, madeUpChars[int(b)%len(madeUpChars)])
			}
		}
	}
	return string(out), nil
}

// Source is the template source of apps (SourceTemplate): ferrybox's own
// templates, and those the user saved when Saved is set.
type Source struct {
	// Saved gives the user's saved templates (LoadDir); nil: none.
	Saved func() ([]Template, error)
}

// Kind is SourceTemplate.
func (Source) Kind() apps.SourceKind { return apps.SourceTemplate }

// Find gives the template named name: ferrybox's own first.
func (s Source) Find(name string) (Template, error) {
	if t, ok := Get(name); ok {
		return t, nil
	}
	if s.Saved != nil {
		saved, err := s.Saved()
		var broken *BrokenError
		if err != nil && !errors.As(err, &broken) {
			return Template{}, err
		}
		for _, t := range saved {
			if t.Name == name {
				return t, nil
			}
		}
	}
	return Template{}, fmt.Errorf("%w: there is no template called %q", ErrNotFound, name)
}

// List gives every template, without compose files: ferrybox's own, then
// the saved ones. Saved ones that can't be read are a *BrokenError, given
// with the others.
func (s Source) List() ([]Template, error) {
	var out []Template
	for _, t := range All() {
		out = append(out, t.Summary())
	}
	var bad error
	if s.Saved != nil {
		saved, err := s.Saved()
		var broken *BrokenError
		if errors.As(err, &broken) {
			bad = err
		} else if err != nil {
			return nil, err
		}
		for _, t := range saved {
			out = append(out, t.Summary())
		}
	}
	return out, bad
}

// Fetch gives a version's inputs: the template as this ferrybox has it,
// with the answers kept with the app.
func (s Source) Fetch(_ context.Context, ref apps.SourceRef) (apps.Inputs, error) {
	t, err := s.Find(ref.Template)
	if err != nil {
		return apps.Inputs{}, err
	}
	return t.Inputs(ref.Answers)
}

// Latest is the template's revision: it changes when a new ferrybox brings
// a changed template, or the user saves it again.
func (s Source) Latest(_ context.Context, ref apps.SourceRef) (string, error) {
	t, err := s.Find(ref.Template)
	if err != nil {
		return "", err
	}
	return t.Revision, nil
}

var _ apps.Filler = Source{}

// Fill is a new app's first variables from its answers (Template.Fill), and
// the SourceRef to keep: its Answers hold no secret and no made-up value. A
// secret answer is taken only from an unlocked page (else apps.ErrLocked).
func (s Source) Fill(_ context.Context, ref apps.SourceRef, unlocked bool) (apps.SourceRef, []apps.VariableChange, error) {
	t, err := s.Find(ref.Template)
	if err != nil {
		return ref, nil, err
	}
	if !unlocked {
		for _, q := range t.Questions {
			if q.Secret && ref.Answers[q.Name] != "" {
				return ref, nil, apps.ErrLocked
			}
		}
	}
	f, err := t.Fill(ref.Answers, nil)
	if err != nil {
		return ref, nil, err
	}
	ref.Answers = f.Answers
	if len(ref.Answers) == 0 {
		ref.Answers = nil
	}
	return ref, f.Variables, nil
}
