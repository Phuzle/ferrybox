package monitor

import (
	"context"
	"database/sql"
	"math"
	"slices"
)

const (
	growthDays  = 14
	growthLeast = 3 // days, before anything is said
	mostFull    = 3650
)

// growth is what a disk gains in a day, from the least that was used each day
// (day: bytes). ok is false when there is too little to say.
//
// The least of a day leaves out what comes and goes, such as a backup that is
// made and sent away. A cleanup is no growth backwards: days are only compared
// with days between the same two cleanups. The middle of all these paces is
// taken, so that one odd day changes little.
func growth(days map[int64]int64, size int64) (perDay int64, ok bool) {
	at := make([]int64, 0, len(days))
	for d := range days {
		at = append(at, d)
	}
	slices.Sort(at)
	if len(at) < growthLeast {
		return 0, false
	}
	// What falls by more than this within a day was a cleanup.
	cleanup := max(size/50, 64<<20)
	part, parts := 0, make([]int, len(at))
	for i := 1; i < len(at); i++ {
		if days[at[i-1]]-days[at[i]] > cleanup {
			part++
		}
		parts[i] = part
	}
	var paces []float64
	for i := range at {
		for j := i + 1; j < len(at) && parts[j] == parts[i]; j++ {
			paces = append(paces, float64(days[at[j]]-days[at[i]])/float64(at[j]-at[i]))
		}
	}
	if len(paces) == 0 {
		return 0, false
	}
	slices.Sort(paces)
	m := paces[len(paces)/2]
	if len(paces)%2 == 0 {
		m = (m + paces[len(paces)/2-1]) / 2
	}
	return int64(math.Round(m)), true
}

// fullIn is in how many days a disk is full at that pace; ok is false when it
// is not, or so late that nobody can say.
func fullIn(size, used, perDay int64) (float64, bool) {
	// Less than a ten thousandth a day is nothing.
	if perDay <= 0 || perDay < size/10000 || size <= 0 {
		return 0, false
	}
	d := float64(max(0, size-used)) / float64(perDay)
	if d > mostFull {
		return 0, false
	}
	return math.Round(d*10) / 10, true
}

// paces is growth for every disk, by its mount. sizes are the disks there are.
func (s store) paces(ctx context.Context, sizes map[string]int64, now int64) (map[string]int64, error) {
	by := map[string]map[int64]int64{}
	first := now/86400 - growthDays
	err := each(ctx, s.conn, func(rows *sql.Rows) error {
		var mount string
		var day, used int64
		if err := rows.Scan(&mount, &day, &used); err != nil {
			return err
		}
		if by[mount] == nil {
			by[mount] = map[int64]int64{}
		}
		by[mount][day] = used
		return nil
	}, `SELECT mount, hour / 24, MIN(used) FROM disks WHERE hour >= ? GROUP BY mount, hour / 24`, first*24)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for mount, size := range sizes {
		if p, ok := growth(by[mount], size); ok {
			out[mount] = p
		}
	}
	return out, nil
}
