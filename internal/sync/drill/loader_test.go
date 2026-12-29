package drill

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type fakeLoader struct {
	got  []string
	fail bool
}

func (f *fakeLoader) TestDump(_ context.Context, kind, database string, dump io.Reader) (string, error) {
	b, err := io.ReadAll(dump)
	if err != nil {
		return "", err
	}
	f.got = append(f.got, kind+" "+database+" "+string(b))
	if f.fail {
		return "", errors.New("ERROR: syntax error")
	}
	return "1 tables, 2 rows, 8 KiB", nil
}

// With a Loader, a test restore loads each dump and calls it tested.
func TestDumpsLoaded(t *testing.T) {
	r := newRig(t)
	l := &fakeLoader{}
	r.Tester.Loader = l
	r.commit("app", "dumps", src{"pg", "postgres", map[string][]byte{"shop.sql": []byte("CREATE TABLE a;")}})
	got := r.test("app", "dumps")
	if got.Result != Passed || got.Parts[0].Result != Passed || !strings.Contains(got.Parts[0].Detail, "2 rows") || len(l.got) != 1 || l.got[0] != "postgres shop CREATE TABLE a;" {
		t.Fatalf("%+v %q", got, l.got)
	}
	l.fail = true
	r.commit("app", "bad", src{"pg", "postgres", map[string][]byte{"shop.sql": []byte("CREATE TABLE a;")}})
	if got = r.test("app", "bad"); got.Result != Failed || got.Parts[0].Result != Failed {
		t.Fatalf("%+v", got)
	}
}
