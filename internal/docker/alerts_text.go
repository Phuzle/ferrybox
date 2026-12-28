package docker

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What alerts say, and what they advise.

// longText is how long something took: 40 seconds, 18 minutes, 2 hours.
func longText(d time.Duration) string {
	n, unit := int(d.Seconds()), "second"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d.Hours()/24), "day"
	case d >= 2*time.Hour:
		n, unit = int(d.Hours()), "hour"
	case d >= time.Minute:
		n, unit = int(d.Minutes()), "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return strconv.Itoa(max(n, 0)) + " " + unit
}

func ordinal(n int) string {
	end := "th"
	if t := n % 100; t < 11 || t > 13 {
		switch n % 10 {
		case 1:
			end = "st"
		case 2:
			end = "nd"
		case 3:
			end = "rd"
		}
	}
	return strconv.Itoa(n) + end
}

func exitText(exit *int) string {
	if exit == nil {
		return ""
	}
	return ", exit code " + strconv.Itoa(*exit)
}

func exitWith(exit *int) string {
	if exit == nil {
		return ""
	}
	return " with exit code " + strconv.Itoa(*exit)
}

// exitMeans is what an exit code says by custom.
func exitMeans(exit int) string {
	switch exit {
	case 0:
		return "it ended as if its work was done"
	case 126:
		return "its command could not be run"
	case 127:
		return "its command was not found"
	case 134:
		return "the program gave up by itself"
	case 137:
		return "it was killed, often for memory"
	case 139:
		return "the program crashed"
	case 143:
		return "it was asked to stop"
	}
	return ""
}

func pastTitle(a *alert) string {
	name := a.key.object
	switch a.key.kind {
	case AlertConnection:
		if a.more.Fault {
			return "Docker did not work"
		}
		return "Docker could not be reached"
	case AlertLowMemory:
		return "Memory was running low"
	case AlertCrashLoop:
		return name + " kept restarting"
	case AlertHealth:
		return name + " failed its health check"
	case AlertDisk:
		return "Docker's disk was nearly full"
	case AlertLogs:
		return "The log of " + name + " was large"
	case AlertBusy:
		return name + " was busy for long"
	case AlertLeftovers:
		return "Test containers were left behind"
	}
	return a.title
}

func memoryBody(m *Machine, list []Container) string {
	text := bytesText(m.Memory-m.MemoryUsed) + " of " + bytesText(m.Memory) + " left."
	if top := byMemory(list); len(top) > 0 {
		if c := top[0]; c.MemLimit > 0 {
			text += fmt.Sprintf(" %s uses the most, %s.", c.Name, bytesText(c.Usage.Memory))
		} else {
			text += fmt.Sprintf(" %s uses %s and has no limit.", c.Name, bytesText(c.Usage.Memory))
		}
	}
	return text
}

// byMemory are the containers that use some, the biggest first.
func byMemory(list []Container) []Container {
	var out []Container
	for _, c := range list {
		if c.Usage != nil && c.Usage.Memory > 0 {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b Container) int { return cmp.Compare(b.Usage.Memory, a.Usage.Memory) })
	return out
}

// connection fills in how Docker cannot be reached: only the way to it, or
// Docker itself.
func (a *alert) connection(host string, st Status) {
	colima := st.Provider == ProviderColima
	a.more.Fault, a.more.Host = st.Health == Fault || st.Health == NoPermission, host
	switch {
	case host != "" && !a.more.Fault:
		a.title, a.body = "Docker on "+host+" can't be reached", sentenceOf(st.Why, "The ssh connection broke")
		a.fact("What broke", "The connection from this computer to "+host+", or "+host+" itself.")
		a.fact("What still runs", "Everything on "+host+", when only the connection broke.")
	case host != "":
		a.title, a.body = "Docker on "+host+" does not answer", sentenceOf(st.Why, "ssh gets in, but Docker does not answer")
		a.fact("What broke", "Docker on "+host+", or the permission to use it. ssh gets in.")
		a.fact("What still runs", "Nobody can tell until Docker answers.")
	case !a.more.Fault:
		a.title, a.body = "Docker can't be reached", "Only the connection broke. The containers still run."
		a.fact("What broke", "Only the connection from this computer to Docker.")
		a.fact("What still runs", "All containers. Programs on this computer can't reach them for now.")
	case colima:
		a.title, a.body = "Docker has stopped working", sentenceOf(st.Why, "Its virtual machine runs, but Docker inside it does not answer")
		a.fact("What broke", "Docker itself. To connect again will not help.")
		a.fact("What still runs", "Nobody can tell until Docker answers.")
	default:
		a.title, a.body = "Docker does not answer", sentenceOf(st.Why, "Its socket is there, but nothing answers")
		a.fact("What broke", "Docker itself, or the permission to use it.")
		a.fact("What still runs", "Nobody can tell until Docker answers.")
	}
	var seen []string
	for _, c := range st.Evidence {
		said := HideText(c.Detail)
		if word := map[bool]string{true: "yes", false: "no"}[c.OK]; !strings.HasPrefix(said, word) {
			said = word + ", " + said
		}
		seen = append(seen, c.Name+": "+said+".")
	}
	if len(seen) > 0 {
		a.fact("What was checked", strings.Join(seen, " "))
	}
}

func (a *alert) connectionSeen(st Status) string {
	switch {
	case st.Provider == ProviderServer:
		return "Still no answer"
	case !a.more.Fault:
		return "Still no answer, but Docker runs"
	case st.Provider == ProviderColima:
		return "Its virtual machine runs, but Docker inside it does not answer either"
	}
	return "Still no answer"
}

func sentenceOf(text, or string) string {
	return strings.TrimSuffix(cmp.Or(text, or), ".") + "."
}

// keptRunning says which containers went on while Docker did not answer.
func keptRunning(list []Container, broke time.Time) string {
	up, kept := 0, 0
	for _, c := range list {
		if isUp(c) {
			up++
			if c.Since.Before(broke) {
				kept++
			}
		}
	}
	switch {
	case up == 0:
		return "No container runs now."
	case kept == up:
		return fmt.Sprintf("All %d containers that run now. They never stopped.", up)
	case kept == 0:
		return fmt.Sprintf("None of the %d containers that run now. All of them started again.", up)
	}
	return fmt.Sprintf("%d of the %d containers that run now. The others started again.", kept, up)
}

func (a *alert) crashFacts(c Container, exit *int) {
	if exit != nil {
		text := strconv.Itoa(*exit)
		if means := exitMeans(*exit); means != "" {
			text += ": " + means
		}
		a.fact("Exit code", text)
	}
	a.fact("Restarts", strconv.Itoa(c.Restarts)+" since it was started")
}

// limitFor is a limit that fits a container that used at most peak: a quarter
// over it, on a round step. The dashboard suggests the same (memFor).
func limitFor(peak int64) int64 {
	const mb, half = 1 << 20, 512 << 20
	want := float64(peak) * 1.25
	for _, v := range []int64{128 * mb, 256 * mb, 512 * mb, 768 * mb, 1024 * mb} {
		if float64(v) >= want {
			return v
		}
	}
	return int64(math.Ceil(want/half-0.01)) * half
}

// largeUnlimited is how much memory a container without a limit must have
// used to be worth one.
const largeUnlimited = 512 << 20

func unlimited(list []Container) []Container {
	var out []Container
	for _, c := range list {
		if c.MemLimit == 0 && c.State != StateStopped && peakOf(c) > largeUnlimited {
			out = append(out, c)
		}
	}
	slices.SortStableFunc(out, func(a, b Container) int { return cmp.Compare(peakOf(b), peakOf(a)) })
	return out
}

func peakOf(c Container) int64 {
	if c.Usage != nil {
		return max(c.MemPeak, c.Usage.Memory)
	}
	return c.MemPeak
}

// fix is what helps a most. list are the containers as they are now.
func (a *alert) fix(st Status, list []Container) *AlertFix {
	if !a.open() {
		return nil
	}
	name := a.key.object
	do := func(what string) *AlertFix { return &AlertFix{Do: what, Container: name} }
	switch a.key.kind {
	case AlertConnection:
		if !a.more.Fault && (st.Provider == ProviderColima || st.Provider == ProviderServer) {
			return do(FixRepair)
		}
	case AlertLowMemory:
		if big := unlimited(list); len(big) > 0 {
			return &AlertFix{Do: FixLimits, Container: big[0].Name}
		}
	case AlertOOM:
		if name != "" {
			return do(FixLimits)
		}
		if big := unlimited(list); len(big) > 0 {
			return &AlertFix{Do: FixLimits, Container: big[0].Name}
		}
	case AlertCrashLoop, AlertLogs:
		return do(FixLogs)
	case AlertHealth:
		return do(FixRestart)
	case AlertDisk:
		return do(FixCleanup)
	case AlertBusy:
		return do(FixLimits)
	case AlertLeftovers:
		return do(FixRules)
	}
	return nil
}

// todo is what one can do about a, as things are now.
func (a *alert) todo(st Status, list []Container, at time.Time) []AlertTodo {
	out := []AlertTodo{}
	add := func(t AlertTodo) { out = append(out, t) }
	name := a.key.object
	i := slices.IndexFunc(list, func(c Container) bool { return c.Name == name })
	if name != "" && i < 0 {
		return out // it is gone
	}
	limits := func() {
		var machine int64 = math.MaxInt64
		if st.Machine != nil && st.Machine.Memory > 0 {
			machine = st.Machine.Memory
		}
		for _, c := range unlimited(list) {
			fits := min(limitFor(peakOf(c)), machine)
			add(AlertTodo{Text: "Limit " + c.Name + " to " + bytesText(fits), Why: "It has no limit. The most it used in 30 days is " + bytesText(peakOf(c)) + ".",
				Fix: &AlertFix{Do: FixLimits, Container: c.Name}})
		}
	}
	switch a.key.kind {
	case AlertConnection:
		colima := st.Provider == ProviderColima
		switch {
		case st.Provider == ProviderServer && !a.open():
		case st.Provider == ProviderServer && !a.more.Fault:
			add(AlertTodo{Text: "Connect again now", Why: "ferrybox also tries by itself. Nothing is restarted on the server.", Fix: &AlertFix{Do: FixRepair}})
			add(AlertTodo{Text: "See what ssh says", Command: "ssh " + a.more.Host})
		case st.Provider == ProviderServer && st.Health == NoPermission:
			add(AlertTodo{Text: "Let your user use Docker there", Why: "Run this on the server. ferrybox sees it within a few minutes.", Command: permissionFix("")})
		case st.Provider == ProviderServer:
			add(AlertTodo{Text: "See what Docker says on the server", Command: "ssh " + a.more.Host + " systemctl status docker"})
		case !a.more.Fault && colima && a.open():
			add(AlertTodo{Text: "Repair the connection", Why: "No container is restarted.", Fix: &AlertFix{Do: FixRepair}})
		case !a.more.Fault && colima:
			add(AlertTodo{Text: "Let ferrybox repair this by itself", Why: "A rule can do it. It makes the connection again and restarts nothing.", Fix: &AlertFix{Do: FixRules}})
		case a.open() && colima:
			add(AlertTodo{Text: "See what Docker says inside its virtual machine", Command: st.colimaCommand("ssh") + " -- systemctl status docker"})
			add(AlertTodo{Text: "Start the virtual machine anew", Why: "This stops every container.", Command: st.machineCommand("restart")})
		case a.open():
			add(AlertTodo{Text: "See what Docker says to your user", Why: "It may not run, or this user may not use it.", Command: "docker ps"})
		}
	case AlertLowMemory:
		limits()
	case AlertOOM:
		if name == "" {
			limits()
			if slices.ContainsFunc(list, func(c Container) bool { return c.Temporary }) {
				add(AlertTodo{Text: "Stop test containers when memory is low", Why: "A rule can do it.", Fix: &AlertFix{Do: FixRules}})
			}
			break
		}
		if limit := list[i].MemLimit; limit > 0 {
			add(AlertTodo{Text: "Raise its limit to " + bytesText(limitFor(limit)), Why: "If it needs this much on a busy day. If it keeps growing after that, it leaks.", Fix: &AlertFix{Do: FixLimits, Container: name}})
		}
		add(AlertTodo{Text: "Read what it said before it ended", Fix: &AlertFix{Do: FixLogs, Container: name}})
	case AlertCrashLoop:
		why := "The reason is mostly in its last lines."
		if e := a.more.Exit; e != nil && *e == 137 {
			why = "It was killed each time. If that was for memory, its log says nothing: raise its limit."
		}
		add(AlertTodo{Text: "Read its log", Why: why, Fix: &AlertFix{Do: FixLogs, Container: name}})
	case AlertHealth:
		add(AlertTodo{Text: "Restart " + name, Why: "It runs but fails its own check, so a restart may help. It is away for a few seconds.", Fix: &AlertFix{Do: FixRestart, Container: name}})
		add(AlertTodo{Text: "Read its log", Fix: &AlertFix{Do: FixLogs, Container: name}})
	case AlertDisk:
		add(AlertTodo{Text: "Free what nothing uses", Why: "Old images, volumes and downloads often take the most.", Fix: &AlertFix{Do: FixCleanup}})
	case AlertLogs:
		add(AlertTodo{Text: "See what fills it", Fix: &AlertFix{Do: FixLogs, Container: name}})
		if list[i].LogCap == 0 {
			add(AlertTodo{Text: "Give its log a size limit", Why: "Docker sets this when it makes a container, so " + name + " has to be made again. Its volumes stay.",
				Command: "docker run --log-opt max-size=50m --log-opt max-file=3 …"})
		}
	case AlertBusy:
		add(AlertTodo{Text: "Look at its log", Why: "It may be stuck in a loop, or simply have much to do.", Fix: &AlertFix{Do: FixLogs, Container: name}})
		add(AlertTodo{Text: "Change its limits", Why: "A lower CPU limit leaves more for the others, a higher one lets it finish sooner.", Fix: &AlertFix{Do: FixLimits, Container: name}})
	case AlertLeftovers:
		if ids := shortIDs(leftBehind(at, list)); ids != "" {
			where := ""
			if st.Provider == ProviderServer {
				where = " Run this on the server."
			}
			add(AlertTodo{Text: "See which they are", Why: strings.TrimSpace("It shows the name and the image of each." + where), Command: "docker inspect --format '{{.Name}} {{.Config.Image}}' " + ids})
			add(AlertTodo{Text: "Remove them", Why: "The command names those that are left now, and none of a test that runs with its helper. Load this page again if it was open for a while. If your tests run without the helper, make sure that none runs." + where,
				Command: "docker rm -f -v " + ids})
		}
		add(AlertTodo{Text: "Stop such containers by a rule", Why: "It stops test containers after some hours without activity, or when memory is low.", Fix: &AlertFix{Do: FixRules}})
	}
	return out
}
