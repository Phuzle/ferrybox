package docker

import (
	"net/http"
	"path"
	"slices"
	"strings"
)

// Folders of a server. They cannot be looked at from here, so what no
// container gets is told by the path alone. A link on the server is not seen
// through; who can make one there can also run any container.

// folderOf checks a folder of the computer that Docker runs on, and gives back
// the path to use.
func (c *Control) folderOf(cl *Client, dir string) (string, error) {
	if c.Host == "" {
		return c.folder(cl, dir)
	}
	return serverFolder(c.Host, dir)
}

// serverSystem are folders that belong to the system: who can write to one of
// them can take the server over, or reads what it keeps secret.
var serverSystem = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run", "/sbin", "/snap", "/sys",
	"/usr/bin", "/usr/lib", "/usr/local/bin", "/usr/local/sbin", "/usr/sbin",
	"/var/lib/containerd", "/var/lib/docker", "/var/lib/systemd", "/var/run", "/var/spool/cron"}

// serverKeys are what in a home folder has keys, or controls Docker.
var serverKeys = []string{".ssh", ".aws", ".gnupg", ".docker", ".kube", ".azure", ".config/gcloud", ".config/gh",
	".password-store", ".local/share/keyrings", ".local/share/docker"}

func serverFolder(host, dir string) (string, error) {
	if !path.IsAbs(dir) || strings.ContainsRune(dir, 0) {
		return "", ctlBad("A folder on %s needs its whole path, such as /srv/project.", host)
	}
	dir = path.Clean(dir)
	no := func(how string) (string, error) {
		return "", ctlRefuse(http.StatusForbidden, "refused", "ferrybox does not give %s on %s to a container: it %s.", dir, host, how)
	}
	below := func(p, up string) bool { return strings.HasPrefix(p, up+"/") }
	if dir == "/" {
		return no("is the whole disk")
	}
	if path.Base(dir) == "docker.sock" {
		return no("is Docker's socket")
	}
	for _, d := range serverSystem {
		switch {
		case dir == d:
			return no("is a folder of the system")
		case below(dir, d):
			return no("is inside " + d + ", a folder of the system")
		case below(d, dir):
			return no("contains " + d + ", a folder of the system")
		}
	}
	home := ""
	switch parts := strings.Split(dir, "/"); {
	case dir == "/home":
		return no("has everybody's home folders")
	case parts[1] == "root":
		home = "/root"
	case parts[1] == "home":
		home = path.Join("/", parts[1], parts[2])
	}
	if dir == home {
		return no("is a home folder. Choose a folder in it")
	}
	if i := slices.IndexFunc(serverKeys, func(k string) bool { return strings.Contains(dir+"/", "/"+k+"/") }); i >= 0 {
		return no("is, or is in, " + serverKeys[i] + ", which has keys or controls Docker")
	}
	for _, k := range serverKeys {
		if home != "" && below(path.Join(home, k), dir) {
			return no("contains " + k + ", which has keys or controls Docker")
		}
	}
	return dir, nil
}
