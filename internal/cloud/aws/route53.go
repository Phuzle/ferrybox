package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Route 53 operations ferrybox runs.
const (
	ListHostedZones          = "list-hosted-zones"
	ListResourceRecordSets   = "list-resource-record-sets"
	ChangeResourceRecordSets = "change-resource-record-sets"
)

// Route53Error is a Route 53 call that did not work.
type Route53Error struct {
	Op string
	// Code is AWS's word (InvalidChangeBatch), "" when AWS did not say one.
	Code string
	// Said is what aws said, secrets hidden.
	Said string
	// Maybe: the request may have been carried out all the same (the answer
	// was lost, or AWS failed in the middle).
	Maybe bool
	err   error
}

func (e *Route53Error) Error() string {
	msg := e.Said
	if msg == "" && e.err != nil {
		msg = e.err.Error()
	}
	return "aws route53 " + e.Op + ": " + msg
}

func (e *Route53Error) Unwrap() error { return e.err }

// awsCodeRE finds AWS's own answer in what the CLI prints. With one, the
// request arrived and was refused.
var awsCodeRE = regexp.MustCompile(`An error occurred \(([A-Za-z0-9.]+)\) when calling`)

// notSentRE matches what the CLI prints when it never sent the request.
var notSentRE = regexp.MustCompile(`(?i)(Could not connect to the endpoint|Unable to locate credentials|could not be found|Partial credentials|Parameter validation failed|ParamValidation|Invalid JSON|Unknown options)`)

// maybeCodes are AWS's words for a failure of its own: what became of the
// request is not known.
var maybeCodes = map[string]bool{"InternalError": true, "InternalFailure": true, "ServiceUnavailable": true, "ServiceUnavailableException": true,
	"RequestTimeout": true, "RequestTimeoutException": true, "500": true, "502": true, "503": true, "504": true}

// HasProfile says whether profile is one of the user's. A name from
// elsewhere never reaches aws.
func (a *CLI) HasProfile(profile string) error {
	if err := ValidProfileName(profile); err != nil {
		return err
	}
	c, err := Load(a.Paths)
	if err != nil {
		return err
	}
	if _, ok := c.Profile(profile); !ok {
		return fmt.Errorf("%w: %s", ErrNoProfile, profile)
	}
	return nil
}

// Route53 runs `aws route53 op` with profile and gives aws's JSON (aws pages
// through lists itself). input is the request; it goes in a private file
// (see inputFile), never in arguments. A write is sent exactly once: by
// itself the CLI sends a request again when the answer is lost, and the
// second try would be refused because of the first.
func (a *CLI) Route53(ctx context.Context, profile, op string, input any) ([]byte, error) {
	if err := a.HasProfile(profile); err != nil {
		return nil, err
	}
	c := call{profile: profile, timeout: time.Minute}
	switch op {
	case ListHostedZones, ListResourceRecordSets:
	case ChangeResourceRecordSets:
		c.env = []string{"AWS_MAX_ATTEMPTS=1"}
	default:
		return nil, fmt.Errorf("aws route53 %q is not one ferrybox runs", op)
	}
	c.args = []string{"route53", op, "--profile", profile, "--output", "json", "--no-cli-pager"}
	if input != nil {
		body, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		path, remove, err := inputFile(a.TempDir, body)
		if err != nil {
			return nil, fmt.Errorf("aws route53 %s: the input file for aws: %w", op, err)
		}
		defer remove()
		c.args = append(c.args, "--cli-input-json", "file://"+path)
	}
	stdout, stderr, err := a.runAWS(ctx, c)
	if err == nil {
		return stdout, nil
	}
	e := &Route53Error{Op: op, Said: lastLine(stderr), err: err}
	if m := awsCodeRE.FindStringSubmatch(stderr); m != nil {
		e.Code, e.Maybe = m[1], maybeCodes[m[1]]
	} else {
		e.Maybe = !notSentRE.MatchString(stderr)
	}
	if signedOutRE.MatchString(stderr) {
		e.err, e.Maybe = ErrSignedOut, false
		e.Said = strings.TrimSpace(ErrSignedOut.Error() + ": " + e.Said)
	}
	return nil, e
}
