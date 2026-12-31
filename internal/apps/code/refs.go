package code

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// What a source may be, as lists of what is allowed. All of it ends up on
// git's command line, where a leading "-" is an option and "ext::" runs a
// program.
var (
	repoPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.][A-Za-z0-9_.-]{0,99}$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./#+=@-]{0,199}$`)
	hostPattern   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	userPattern   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
	pathPattern   = regexp.MustCompile(`^[A-Za-z0-9_~./+@%-]+$`)
	portPattern   = regexp.MustCompile(`^[0-9]{1,5}$`)
)

// CheckRepo takes owner/repo as GitHub names them.
func CheckRepo(repo string) error {
	_, name, _ := strings.Cut(repo, "/")
	if !repoPattern.MatchString(repo) || name == "." || name == ".." || strings.HasSuffix(strings.ToLower(name), ".git") {
		return fmt.Errorf("%q is not a repo: write it as owner/name", repo)
	}
	return nil
}

// CheckBranch takes a branch's name as git does, but for signs no branch
// needs. "" is allowed: the source's main one.
func CheckBranch(b string) error {
	bad := b != "" && (!branchPattern.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "@{") || strings.Contains(b, "//") ||
		strings.HasSuffix(b, "/") || strings.HasSuffix(b, "."))
	for part := range strings.SplitSeq(b, "/") {
		bad = bad || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock")
	}
	if bad {
		return fmt.Errorf("%q is not a branch's name", b)
	}
	return nil
}

var errURL = errors.New("write the address as https://host/owner/repo, ssh://git@host/repo or git@host:owner/repo")

// checkURL takes https and ssh addresses only, with no login in them, and
// says which of the two it is.
func checkURL(raw string) (transport string, err error) {
	if raw == "" || len(raw) > 500 || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errURL
	}
	if strings.HasPrefix(raw, "-") || strings.Contains(raw, "::") {
		return "", errURL
	}
	path := ""
	if scheme, _, ok := strings.Cut(raw, "://"); ok {
		u, err := url.Parse(raw)
		if err != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
			return "", errURL
		}
		if _, has := u.User.Password(); has || scheme == "https" && u.User != nil {
			return "", errors.New("the address has a login in it: leave it out. For a private repo use ssh, or GitHub with gh")
		}
		switch scheme {
		case "https", "ssh":
			transport = scheme
		default:
			return "", fmt.Errorf("ferrybox reads code over https and ssh, not %s", visible(scheme))
		}
		if !hostPattern.MatchString(u.Hostname()) || u.Port() != "" && !portPattern.MatchString(u.Port()) ||
			u.User != nil && !userPattern.MatchString(u.User.Username()) {
			return "", errURL
		}
		path = u.EscapedPath()
		if un, err := url.PathUnescape(path); err != nil || strings.HasPrefix(strings.TrimLeft(un, "/"), "-") || strings.ContainsFunc(un, unicode.IsControl) {
			return "", errURL
		}
	} else {
		// user@host:path, as ssh writes it. The user is needed: "host:path"
		// is too close to a name of something else.
		login, p, ok := strings.Cut(raw, ":")
		user, host, ok2 := strings.Cut(login, "@")
		if !ok || !ok2 || !userPattern.MatchString(user) || !hostPattern.MatchString(host) {
			return "", errURL
		}
		transport, path = "ssh", p
	}
	if t := strings.TrimLeft(path, "/"); t == "" || strings.HasPrefix(t, "-") || !pathPattern.MatchString(path) {
		return "", errURL
	}
	return transport, nil
}

// checkFolder gives the folder itself, with links resolved: it must be a
// git repo's top.
func checkFolder(folder string) (string, error) {
	if !filepath.IsAbs(folder) || strings.ContainsFunc(folder, unicode.IsControl) {
		return "", errors.New("give the folder's whole path, from /")
	}
	dir, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", fmt.Errorf("%s can't be opened", folder)
	}
	if !isRepo(dir) {
		return "", fmt.Errorf("%s is not the top folder of a git repo: ferrybox reads what is committed there", folder)
	}
	return dir, nil
}

// Clean checks what is asked for and gives it with only the fields of its
// Via. It connects nowhere.
func Clean(ref apps.SourceRef) (apps.SourceRef, error) {
	out := apps.SourceRef{Kind: apps.SourceCode, Via: ref.Via, Branch: ref.Branch}
	if err := CheckBranch(ref.Branch); err != nil {
		return out, err
	}
	switch ref.Via {
	case apps.ViaGH, apps.ViaApp:
		out.Repo = ref.Repo
		return out, CheckRepo(ref.Repo)
	case apps.ViaGit:
		out.URL = ref.URL
		_, err := checkURL(ref.URL)
		return out, err
	case apps.ViaFolder:
		out.Folder = ref.Folder
		_, err := checkFolder(ref.Folder)
		return out, err
	}
	return out, fmt.Errorf("ferrybox does not know the way %q to code: gh, folder, app or git", visible(string(ref.Via)))
}

// visible is s for an error: what a terminal or page could take as more
// than text is gone, and it is short.
func visible(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
