package docker

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Containers that tests made with testcontainers. A helper container, the
// reaper, removes them after the test. Without it they run on for ever.

const (
	labelTests = "org.testcontainers"

	leftMany   = 10 // so many are worth an alert
	leftFew    = 5  // fewer are not
	leftAge    = 15 * time.Minute
	leftSettle = 2 * time.Minute // until their memory is measured
)

// labelsSession name the run of tests that a container is of. Each language
// has its own.
var labelsSession = []string{labelTests + ".session-id", labelTests + ".sessionId", labelTests + ".resource-reaper-session"}

// testMark is what the labels of testcontainers say.
type testMark struct {
	session string
	reaper  bool
}

func testMarkOf(labels map[string]string, image string) *testMark {
	var m testMark
	for _, l := range labelsSession {
		m.session = cmp.Or(m.session, labels[l])
	}
	m.reaper = labels[labelTests+".ryuk"] == "true" || strings.Contains(image, "testcontainers/ryuk")
	if labels[labelTests] != "true" && m == (testMark{}) {
		return nil
	}
	return &m
}

// leftBehind are the test containers that still run a while after they were
// started, without a reaper for them.
func leftBehind(at time.Time, list []Container) []Container {
	var reapers, out []Container
	for _, c := range list {
		if c.tests != nil && c.tests.reaper && isUp(c) {
			reapers = append(reapers, c)
		}
	}
	for _, c := range list {
		if c.tests == nil || c.tests.reaper || !isUp(c) || at.Sub(c.Since) < leftAge {
			continue
		}
		if s := c.tests.session; !slices.ContainsFunc(reapers, func(r Container) bool {
			return s == "" || r.tests.session == s || strings.Contains(r.Name, s)
		}) {
			out = append(out, c)
		}
	}
	return out
}

// leftovers is the one alert about them. Nothing removes them but the user.
func (x *Alerts) leftovers(at time.Time, list []Container) (opened, over *alert) {
	k := alertKey{AlertLeftovers, ""}
	left := leftBehind(at, list)
	n, used := len(left), int64(0)
	for _, c := range left {
		if c.Usage != nil {
			used += c.Usage.Memory
		}
	}
	body := fmt.Sprintf("%d containers that tests made still run", n)
	if used > 0 {
		body += ", and use " + bytesText(used) + " of memory together"
	}
	body += ". The helper that removes them after a test is gone."
	a := x.open[k]
	if a == nil {
		since, ok := x.wrongFor(k, at, n >= leftMany, leftSettle)
		if !ok {
			return nil, nil
		}
		a = &alert{key: k, tone: toneWarn, at: since, title: "Test containers are left behind", body: body}
		a.step(since, fmt.Sprintf("%d test containers run for more than 15 minutes, without their helper", n))
		return x.begin(a), nil
	}
	if n >= leftFew {
		x.say(a, at, body)
	}
	since, ok := a.wellFor(at, n < leftFew, goneSettle)
	switch {
	case !ok:
		return nil, nil
	case n == 0:
		return nil, x.end(a, since, "None of them runs any more. Over", "The test containers are gone")
	}
	return nil, x.end(a, since, fmt.Sprintf("Only %d of them still run. Over", n), "Most test containers are gone")
}

// shortIDs names containers in a command.
func shortIDs(list []Container) string {
	var ids []string
	for _, c := range list {
		if hexName.MatchString(c.ID) { // it goes into a shell
			ids = append(ids, c.ID[:12])
		}
	}
	return strings.Join(ids, " ")
}
