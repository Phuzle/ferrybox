package ops

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Sweep removes the secret entries of environments and domains that are no
// longer in the record: app-env:<environment>:<revision> and
// app-auth:<domain>. Removing an environment, app or domain deletes its rows
// first and its secrets after; when the second step fails, nothing else
// finds those entries again. It runs once when the daemon starts.
//
// It reads the secret store's ids first and the tables after, so an entry
// written meanwhile belongs to a row that is already there. When a table
// can't be read, it removes nothing. Ids go by number and are never given
// again (AUTOINCREMENT), so an entry without a row is never someone's.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	if s.Secrets == nil || s.DB == nil {
		return 0, nil
	}
	ids, err := s.Secrets.List()
	if err != nil {
		return 0, err
	}
	envs, err := s.rows(ctx, `SELECT id FROM apps_environments`)
	if err != nil {
		return 0, err
	}
	domains, err := s.rows(ctx, `SELECT id FROM apps_domains`)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		var owner int64
		var known map[int64]bool
		if rest, ok := strings.CutPrefix(id, "app-env:"); ok {
			env, _, ok := strings.Cut(rest, ":")
			if !ok {
				continue
			}
			owner, known = number(env), envs
		} else if rest, ok := strings.CutPrefix(id, "app-auth:"); ok {
			owner, known = number(rest), domains
		} else {
			continue
		}
		if owner <= 0 || known[owner] {
			continue
		}
		if err := s.Secrets.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// number reads a positive decimal id; 0 for anything else.
func number(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != s {
		return 0
	}
	return n
}

func (s *Service) rows(ctx context.Context, query string) (map[int64]bool, error) {
	rows, err := s.DB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
