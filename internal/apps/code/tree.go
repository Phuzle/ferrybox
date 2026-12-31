package code

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode"
)

// tree is what a commit holds, as git lists it. Nothing of it is written as
// a file: names and links are checked on the list.
type tree struct {
	files map[string]entry  // by path
	links map[string]string // path to where it points
	dirs  map[string]bool
}

type entry struct {
	mode, sum string
	size      int64
}

const linkMode = "120000"

// maxLink is the longest a link's target can be; more is no link of anyone's.
const maxLink = 4096

// readTree lists the commit and refuses what no folder may have: too much,
// names that lead elsewhere, links that leave the folder.
func (f *fetched) readTree(ctx context.Context) (*tree, error) {
	out, err := f.g.run(ctx, f.dir, nil, 64<<20, "ls-tree", "-r", "-z", "-l", "--full-tree", f.commit)
	if errors.Is(err, errTooBig) {
		return nil, fmt.Errorf("the repo has more than %d files: ferrybox does not take it", maxFiles)
	}
	if err != nil {
		return nil, err
	}
	t := &tree{files: map[string]entry{}, links: map[string]string{}, dirs: map[string]bool{".": true}}
	var total int64
	for line := range strings.SplitSeq(string(out), "\x00") {
		if line == "" {
			continue
		}
		meta, name, ok := strings.Cut(line, "\t")
		x := strings.Fields(meta) // mode type sum size
		if !ok || len(x) != 4 {
			return nil, errors.New("git's list of the files makes no sense")
		}
		if err := checkName(name); err != nil {
			return nil, err
		}
		if len(t.files) >= maxFiles {
			return nil, fmt.Errorf("the repo has more than %d files: ferrybox does not take it", maxFiles)
		}
		if x[1] != "blob" {
			continue // a submodule: another repo, not fetched
		}
		size, err := strconv.ParseInt(x[3], 10, 64)
		if err != nil {
			return nil, errors.New("git's list of the files makes no sense")
		}
		if total += size; total > maxTree {
			return nil, fmt.Errorf("the files of the repo are larger than %d MB: ferrybox does not take it", maxTree>>20)
		}
		t.files[name] = entry{mode: x[0], sum: x[2], size: size}
		for d := path.Dir(name); !t.dirs[d]; d = path.Dir(d) {
			t.dirs[d] = true
		}
		if x[0] == linkMode {
			if size > maxLink {
				return nil, fmt.Errorf("the link %s makes no sense", visible(name))
			}
			b, err := f.blob(ctx, x[2], maxLink)
			if err != nil {
				return nil, err
			}
			t.links[name] = string(b)
		}
	}
	for name := range t.links {
		if _, err := t.resolve(name); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func checkName(name string) error {
	bad := name == "" || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == '\\' })
	for part := range strings.SplitSeq(name, "/") {
		bad = bad || part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git")
	}
	if bad {
		return fmt.Errorf("the repo has a file called %q: ferrybox does not take it", visible(name))
	}
	return nil
}

// resolve gives the path name leads to, over every link on the way, as a
// computer that opens it does; an error when that leaves the folder. A path
// to nothing is given as it is.
func (t *tree) resolve(name string) (string, error) {
	leaves := fmt.Errorf("the link %s leads out of the repo: ferrybox does not take it", visible(name))
	at := "."
	todo := strings.Split(name, "/")
	for steps := 0; len(todo) > 0; steps++ {
		if steps > 10_000 {
			return "", fmt.Errorf("the link %s leads in a circle", visible(name))
		}
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if at == "." {
				return "", leaves
			}
			at = path.Dir(at)
			continue
		}
		next := path.Join(at, part)
		to, link := t.links[next]
		if !link {
			at = next
			continue
		}
		if strings.HasPrefix(to, "/") || to == "" || strings.Contains(to, "\x00") {
			return "", leaves
		}
		todo = append(strings.Split(to, "/"), todo...)
		if len(todo) > 10_000 {
			return "", fmt.Errorf("the link %s leads in a circle", visible(name))
		}
	}
	return at, nil
}
