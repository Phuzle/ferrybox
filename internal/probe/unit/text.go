package unit

import (
	_ "embed"
	"errors"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/probe"
)

//go:embed common.sh
var commonText string

//go:embed install.sh
var installText string

//go:embed remove.sh
var removeText string

//go:embed check.sh
var checkText string

// putText writes for the folder's group (it is set-group-ID), then renames.
func putText(folder, file string) string {
	return "[ -w " + folder + " ] || exit " + strconv.Itoa(NoPlace) + "; umask 027 && cat > " + folder + "/.new && mv -f " + folder + "/.new " + file
}

// script puts values before a text. Everything is in a function that the last
// line calls: sh reads a script as it runs it, and one that was cut must not
// run at all.
func script(text string, set ...string) string {
	var b strings.Builder
	b.WriteString("main() {\n")
	for i := 0; i+1 < len(set); i += 2 {
		b.WriteString(set[i] + "=" + quote(set[i+1]) + "\n")
	}
	for _, v := range [][2]string{
		{"service", Service("KEY_LINE", "HOME_LINE")}, {"health_service", healthService}, {"health_timer", healthTimer},
	} {
		if strings.Contains(text, `"$`+v[0]+`"`) {
			b.WriteString(v[0] + "=" + quote(v[1]) + "\n")
		}
	}
	b.WriteString(commonText)
	b.WriteString(text)
	b.WriteString("\n}\nmain\n")
	return b.String()
}

// Service is the probe's unit. It is held to its size by the system, and can
// do nothing but read figures, write to one folder and make connections.
func Service(keyLine, homeLine string) string {
	return `# Made by ferrybox. Switching monitoring off removes it.
[Unit]
Description=ferrybox: measures this server
Documentation=https://docs.phuzle.com/ferrybox
After=network.target time-sync.target
StartLimitIntervalSec=0

[Service]
Type=notify
NotifyAccess=main
User=` + probe.User + `
Group=` + probe.User + `
ExecStart=` + probe.Program + ` run
` + keyLine + `
Restart=always
RestartSec=10
WatchdogSec=150
TimeoutStartSec=60
TimeoutStopSec=10
Environment=GOMAXPROCS=1

# What it may use.
CPUQuota=5%
CPUWeight=5
MemoryMax=32M
MemorySwapMax=0
TasksMax=24
LimitNOFILE=256
Nice=19
IOSchedulingClass=idle
OOMScoreAdjust=1000

# What it may do.
NoNewPrivileges=yes
CapabilityBoundingSet=
AmbientCapabilities=
ProtectSystem=strict
ReadWritePaths=` + Data + `
RuntimeDirectory=` + strings.TrimPrefix(RunDir, "/run/") + `
NoExecPaths=/
ExecPaths=` + probe.Program + `
` + homeLine + `
PrivateTmp=yes
PrivateDevices=yes
ProtectProc=invisible
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallErrorNumber=EPERM
RemoveIPC=yes
UMask=0022

[Install]
WantedBy=multi-user.target
`
}

// The part that asks Docker. It is root, as Docker's socket is root's, but
// without any of root's rights over the rest, and without network.
const healthService = `# Made by ferrybox. Switching monitoring off removes it.
[Unit]
Description=ferrybox: asks Docker which containers are healthy
Documentation=https://docs.phuzle.com/ferrybox

[Service]
Type=oneshot
ExecStart=` + probe.Program + ` health
Group=` + probe.User + `
UMask=0027
RuntimeDirectory=ferrybox-health
RuntimeDirectoryMode=0750
RuntimeDirectoryPreserve=yes
TimeoutStartSec=30
LogLevelMax=notice
Environment=GOMAXPROCS=1

CPUQuota=5%
CPUWeight=5
MemoryMax=32M
MemorySwapMax=0
TasksMax=24
Nice=19
IOSchedulingClass=idle
OOMScoreAdjust=1000

NoNewPrivileges=yes
CapabilityBoundingSet=
ProtectSystem=strict
NoExecPaths=/
ExecPaths=` + probe.Program + `
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
PrivateNetwork=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictAddressFamilies=AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallErrorNumber=EPERM
`

const healthTimer = `# Made by ferrybox. Switching monitoring off removes it.
[Unit]
Description=ferrybox: asks Docker once a minute which containers are healthy

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
AccuracySec=5s

[Install]
WantedBy=timers.target
`

func files(health bool) []File {
	list := []File{
		{probe.Program, "the program, checked against a sum built into ferrybox"},
		{probe.UnitFile, "starts it, and holds it to its limits"},
		{probe.DataDir, "its figures for 7 days, at most 11 MB, and the settings that each ferrybox leaves there, sealed"},
		{probe.KeyDir, "its key, which only root and the probe can read"},
		{probe.User, "the user it runs as, without rights and without a login"},
		{"/var/lib/systemd/credential.secret", "systemd's own key for this server, if there is none yet: it encrypts the probe's key. It stays, as other services may use it by then"},
	}
	if health {
		list = append(list, File{"/etc/systemd/system/" + HealthUnit, "the part that asks Docker for health checks, as root and without network"},
			File{"/etc/systemd/system/" + probe.HealthTimer, "starts that part once a minute"})
	}
	return list
}

// ParseCheck reads CheckScript's answer.
func ParseCheck(out string) (Found, error) {
	v := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.HasPrefix(name, "fbx_") {
			v[strings.TrimPrefix(name, "fbx_")] = value
		}
	}
	f := Found{
		OS: v["name"], Arch: v["arch"], Kernel: v["kernel"], Root: v["root"], Docker: v["docker"] == "1",
		Installed: v["installed"], Running: v["running"] == "1", Health: v["health"] == "1", Leftovers: v["leftovers"] == "1",
	}
	switch f.Root {
	case "root", "free", "password", "none":
	default:
		v["end"] = ""
	}
	if v["end"] != "1" {
		return Found{}, errors.New("the server did not answer as expected")
	}
	f.Systemd, _ = strconv.Atoi(v["systemd"])
	switch f.Arch {
	case "x86_64":
		f.Arch = "amd64"
	case "aarch64":
		f.Arch = "arm64"
	}
	switch {
	case f.Systemd == 0:
		f.Reason = "no_systemd"
	case !supported(v["id"], v["version"]):
		f.Reason = "os"
	case f.Arch != "amd64" && f.Arch != "arm64":
		f.Reason = "arch"
	case v["cgroup2"] != "1" || f.Systemd < 249:
		f.Reason = "old_kernel"
	}
	return f, nil
}

// supported are the systems that this was tested on, and later ones of them.
func supported(id, version string) bool {
	major, minor, _ := strings.Cut(version, ".")
	a, err := strconv.Atoi(major)
	b, _ := strconv.Atoi(minor)
	if err != nil {
		return false
	}
	switch id {
	case "ubuntu":
		return a > 22 || a == 22 && b >= 4
	case "debian":
		return a >= 12
	}
	return false
}
