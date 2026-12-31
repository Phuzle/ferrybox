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
	steps int               // taken by resolve, for all links together
}

type entry struct {
	mode, sum string
	size      int64
}

const linkMode = "120000"

const (
	maxLink = 4096 // the longest a link's target or a path can be; more is no one's
	// A few links that lead over one another can take a computer hours to
	// follow: so many links, and so many steps for all of them.
	maxLinks = 2_000
	maxSteps = 200_000
)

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
	t := &tree{files: map[string]entry{}, links: map[string]string{}}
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
		if x[0] == linkMode {
			if size > maxLink {
				return nil, fmt.Errorf("the link %s makes no sense", visible(name))
			}
			if t.links[name] = ""; len(t.links) > maxLinks {
				return nil, fmt.Errorf("the repo has more than %d links: ferrybox does not take it", maxLinks)
			}
		}
	}
	for name := range t.links {
		b, err := f.blob(ctx, t.files[name].sum, maxLink)
		if err != nil {
			return nil, err
		}
		t.links[name] = string(b)
	}
	return t, t.checkLinks(ctx)
}

// checkLinks refuses a link that leaves the folder.
func (t *tree) checkLinks(ctx context.Context) error {
	for name := range t.links {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if _, err := t.resolve(name); err != nil {
			return err
		}
	}
	return nil
}

func checkName(name string) error {
	bad := name == "" || len(name) > maxLink || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == '\\' })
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
		if t.steps++; t.steps > maxSteps {
			return "", errors.New("the links of the repo lead over too many others: ferrybox does not take it")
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
		if len(next) > maxLink {
			return "", fmt.Errorf("the link %s makes no sense", visible(name))
		}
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
