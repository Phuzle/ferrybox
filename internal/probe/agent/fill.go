package agent

import (
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/judge"
)

// How disks fill up: the average of every three hours for a week, and from
// that the pace.
const (
	fillEvery = 3 * 60 * 60 // seconds
	fillKeep  = 7 * 24 / 3
	fillShort = 2 * 24 / 3 // the last two days
	fillLeast = 9          // a day
	// freedPart: this much of a disk gone within freedWithin samples is worth
	// a word.
	freedPart   = 0.05
	freedWithin = 20
)

type fill struct {
	At   int64 `json:"t"` // the start of the three hours
	Used int64 `json:"u"` // the average
	N    int64 `json:"n"` // of so many
}

type freed struct {
	mount string
	bytes int64
}

type fills struct {
	kept   map[string][]fill
	recent map[string][]int64
	known  map[string]judge.Pace
	count  int
}

func newFills(kept map[string][]fill) fills {
	if kept == nil {
		kept = map[string][]fill{}
	}
	return fills{kept: kept, recent: map[string][]int64{}}
}

func (f *fills) shift(d time.Duration) {
	for _, list := range f.kept {
		for i := range list {
			list[i].At += int64(d / time.Second)
		}
	}
}

// add takes in how full the disks are, and says where much was freed.
func (f *fills) add(at int64, disks []probe.Disk) (out []freed) {
	for _, d := range disks {
		list := f.kept[d.Mount]
		if n := len(list); n == 0 || at-list[n-1].At >= fillEvery {
			list = append(list, fill{At: at / fillEvery * fillEvery})
			// What is older than a week, also when the probe was away.
			list = slices.DeleteFunc(list, func(x fill) bool { return at-x.At > fillKeep*fillEvery })
		}
		last := &list[len(list)-1]
		last.N++
		last.Used += (d.Used - last.Used) / last.N
		f.kept[d.Mount] = list

		r := append(f.recent[d.Mount], d.Used)
		if len(r) > freedWithin {
			r = r[1:]
		}
		// Told when it has stopped falling, so that it is one event.
		if n := len(r); n > 1 && r[n-1] >= r[n-2] {
			if gone := slices.Max(r) - d.Used; float64(gone) > freedPart*float64(d.Size) {
				out = append(out, freed{d.Mount, gone})
				r = []int64{d.Used}
			}
		}
		f.recent[d.Mount] = r
	}
	for m := range f.kept {
		if !slices.ContainsFunc(disks, func(d probe.Disk) bool { return d.Mount == m }) && at-f.kept[m][len(f.kept[m])-1].At > 24*60*60 {
			delete(f.kept, m)
		}
	}
	return out
}

// pace is reckoned anew every five minutes.
func (f *fills) pace() map[string]judge.Pace {
	if f.count++; f.known != nil && f.count%20 != 0 {
		return f.known
	}
	f.known = make(map[string]judge.Pace, len(f.kept))
	for m, list := range f.kept {
		if len(list) < fillLeast || list[len(list)-1].At-list[0].At < (fillLeast-1)*fillEvery {
			continue
		}
		// The slower one of the week and of the last two days: a disk that
		// has stopped filling up is no reason to worry.
		p := min(slope(list), slope(list[max(len(list)-fillShort, 0):]))
		f.known[m] = judge.Pace{PerDay: p, Known: true}
	}
	return f.known
}

// slope is the median of the slopes between all pairs, in bytes a day: one
// large file, or one cleanup, does not bend it.
func slope(list []fill) float64 {
	var all []float64
	for i, a := range list {
		for _, b := range list[i+1:] {
			if b.At > a.At {
				all = append(all, float64(b.Used-a.Used)/float64(b.At-a.At))
			}
		}
	}
	if len(all) == 0 {
		return 0
	}
	slices.Sort(all)
	return all[len(all)/2] * 24 * 60 * 60
}
