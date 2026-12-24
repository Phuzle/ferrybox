package history

import (
	"cmp"
	"context"
	"database/sql"
	"math"
	"slices"
	"time"
)

// AppSize is how much disk space one app's backups take.
type AppSize struct {
	App   string
	Bytes int64
}

const (
	measureTimeout = 30 * time.Second
	// A growth needs forecastPoints daily points over forecastSpan: with
	// fewer, one large backup would decide it. It is read from the last
	// growthPoints.
	forecastPoints = 7
	forecastSpan   = 6*24*time.Hour - 12*time.Hour // the hour of a day's point varies
	growthPoints   = 30
	growthWindow   = 45 * 24 * time.Hour
	// Less than steadyBelow a day is noise.
	steadyBelow = 1_000_000
	// An app with more than a bigShare-th of everything is a big one.
	bigShare = 10
	// maxForecast is as far as a forecast goes, in days.
	maxForecast = 3650
)

// measure keeps the sizes once a day. When they cannot be read, the next
// tick tries again.
func (s *Service) measure(ctx context.Context) {
	conn, log := s.db()
	now := s.now()
	day := now.Local().Format(time.DateOnly)
	if conn == nil || s.Usage == nil || s.measured == day {
		return
	}
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM history_storage WHERE day = ?`, day).Scan(&n); err != nil {
		log.Warn("history: storage", "err", err)
		return
	} else if n > 0 {
		s.measured = day
		return
	}
	ctx, cancel := context.WithTimeout(ctx, measureTimeout)
	defer cancel()
	apps, err := s.Usage(ctx)
	if err != nil {
		log.Debug("history: cannot measure the backups yet", "err", err)
		return
	}
	var free sql.NullInt64
	if f, _, err := s.Disk(); err == nil {
		free = sql.NullInt64{Int64: f, Valid: true}
	}
	err = s.tx(ctx, conn, func(tx *sql.Tx) error {
		var total int64
		for _, a := range apps {
			total += a.Bytes
			if _, err := tx.ExecContext(ctx, `INSERT INTO history_storage_apps (day, app, at, bytes) VALUES (?, ?, ?, ?)
				ON CONFLICT (day, app) DO UPDATE SET at = excluded.at, bytes = excluded.bytes`, day, a.App, now.UnixMilli(), a.Bytes); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO history_storage (day, at, bytes, free) VALUES (?, ?, ?, ?)`, day, now.UnixMilli(), total, free)
		return err
	})
	if err != nil {
		log.Warn("history: the backups' sizes are not saved", "err", err)
		return
	}
	s.measured = day
	s.tell(map[string]bool{ChangeStorage: true})
}

// SizePoint is one day's size.
type SizePoint struct {
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

// TotalPoint is one day's size of everything, and the free space then.
type TotalPoint struct {
	SizePoint
	FreeBytes *int64 `json:"freeBytes"`
}

// StorageNow is measured when asked.
type StorageNow struct {
	Bytes      int64  `json:"bytes"`
	FreeBytes  *int64 `json:"freeBytes"`
	DiskBytes  *int64 `json:"diskBytes"`
	FloorBytes int64  `json:"floorBytes"`
}

// AppStorage is one app's size and growth.
type AppStorage struct {
	App   string `json:"app"`
	Bytes int64  `json:"bytes"`
	// PerDay is nil until there is a week of points, Change30 until there
	// is a point about 30 days old.
	PerDay   *int64      `json:"perDay"`
	Change30 *int64      `json:"change30"`
	Points   []SizePoint `json:"points"`
}

// The states of a forecast.
const (
	ForecastUnknown = "unknown" // not enough data yet
	ForecastSteady  = "steady"
	ForecastFull    = "full"
)

// Forecast is when the free space above the floor is used up.
type Forecast struct {
	State  string     `json:"state"`
	PerDay *int64     `json:"perDay"`
	Days   *float64   `json:"days"`
	At     *time.Time `json:"at"`
}

// Storage is the answer to GET /v1/history/storage.
type Storage struct {
	Since    *time.Time   `json:"since"`
	Now      StorageNow   `json:"now"`
	Points   []TotalPoint `json:"points"`
	Apps     []AppStorage `json:"apps"`
	Forecast Forecast     `json:"forecast"`
}

// Storage is what the backups take, day by day over the last days, and
// where that leads.
func (s *Service) Storage(ctx context.Context, days int) (Storage, error) {
	now := s.now()
	out := Storage{Points: []TotalPoint{}, Apps: []AppStorage{}, Forecast: Forecast{State: ForecastUnknown}}
	conn, _ := s.db()
	if conn == nil || s.Usage == nil {
		return out, errOff
	}
	sizes, err := s.Usage(ctx)
	if err != nil {
		return out, err
	}
	out.Now.FloorBytes = s.Floor
	if free, size, err := s.Disk(); err == nil {
		out.Now.FreeBytes, out.Now.DiskBytes = &free, &size
	}
	var since sql.NullInt64
	if err := conn.QueryRowContext(ctx, `SELECT MIN(at) FROM history_storage`).Scan(&since); err != nil {
		return out, err
	}
	out.Since = msPtr(since)

	from := now.Add(-time.Duration(days) * 24 * time.Hour)
	rows, err := conn.QueryContext(ctx, `SELECT at, bytes, free FROM history_storage WHERE at >= ? ORDER BY at`, from.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var free sql.NullInt64
		var p TotalPoint
		if err := rows.Scan(&at, &p.Bytes, &free); err != nil {
			return out, err
		}
		p.At = ms(at)
		if free.Valid {
			p.FreeBytes = &free.Int64
		}
		out.Points = append(out.Points, p)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	// An app's growth needs growthWindow, whatever is asked for.
	oldest := from
	if g := now.Add(-growthWindow); g.Before(oldest) {
		oldest = g
	}
	points := map[string][]SizePoint{}
	rows, err = conn.QueryContext(ctx, `SELECT app, at, bytes FROM history_storage_apps WHERE at >= ? ORDER BY at`, oldest.UnixMilli())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var app string
		var at int64
		var p SizePoint
		if err := rows.Scan(&app, &at, &p.Bytes); err != nil {
			return out, err
		}
		p.At = ms(at)
		points[app] = append(points[app], p)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	var perDay, left int64 // left: the bytes of apps without a growth yet
	known := false
	for _, a := range sizes {
		all := points[a.App]
		app := AppStorage{App: a.App, Bytes: a.Bytes, Points: []SizePoint{}, PerDay: growth(all, now)}
		for _, p := range all {
			if !p.At.Before(from) {
				app.Points = append(app.Points, p)
			}
			// The newest point about 30 to 37 days old: the machine may
			// have been off on the day itself.
			if age := now.Sub(p.At); age >= 29*24*time.Hour+12*time.Hour && age <= 37*24*time.Hour {
				change := a.Bytes - p.Bytes
				app.Change30 = &change
			}
		}
		if app.PerDay != nil {
			known = true
			perDay += *app.PerDay
		} else {
			left += a.Bytes
		}
		out.Now.Bytes += a.Bytes
		out.Apps = append(out.Apps, app)
	}
	slices.SortFunc(out.Apps, func(a, b AppStorage) int { return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.App, b.App)) })
	if known {
		out.Forecast = forecast(perDay, out.Now, now)
	}
	// "Steady" would be a guess with a big new app left out.
	if out.Forecast.State == ForecastSteady && left > out.Now.Bytes/bigShare {
		out.Forecast = Forecast{State: ForecastUnknown}
	}
	return out, nil
}

func forecast(perDay int64, disk StorageNow, now time.Time) Forecast {
	switch {
	case perDay < steadyBelow:
		return Forecast{State: ForecastSteady, PerDay: &perDay}
	case disk.FreeBytes == nil:
		return Forecast{State: ForecastUnknown}
	}
	left := max(0, *disk.FreeBytes-disk.FloorBytes)
	days := min(maxForecast, math.Round(float64(left)*10/float64(perDay))/10)
	at := now.Add(time.Duration(days * 24 * float64(time.Hour))).UTC().Truncate(time.Hour)
	return Forecast{State: ForecastFull, PerDay: &perDay, Days: &days, At: &at}
}

// growth is how much an app grows a day: the median of the slopes between
// every two of its last points (Theil and Sen), which one large backup or
// one clean-up does not move much. nil means not enough data yet.
func growth(points []SizePoint, now time.Time) *int64 {
	for len(points) > 0 && now.Sub(points[0].At) > growthWindow {
		points = points[1:]
	}
	points = points[max(0, len(points)-growthPoints):]
	n := len(points)
	if n < forecastPoints || points[n-1].At.Sub(points[0].At) < forecastSpan {
		return nil
	}
	var slopes []float64
	for i, a := range points {
		for _, b := range points[i+1:] {
			if d := b.At.Sub(a.At).Hours() / 24; d > 0 {
				slopes = append(slopes, float64(b.Bytes-a.Bytes)/d)
			}
		}
	}
	slices.Sort(slopes)
	m := len(slopes) / 2
	mid := slopes[m]
	if len(slopes)%2 == 0 {
		mid = (slopes[m-1] + mid) / 2
	}
	out := int64(math.Round(mid))
	return &out
}
