package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Read-only pages of Huawei Health. Nothing here may tap a save, delete, edit,
// share or settings control; the only button used is SYNC.

// reading holds what every health answer carries.
type reading struct {
	LastSync *string           `json:"last_sync" jsonschema:"when this phone last synced with Huawei's cloud. The watch reaches the cloud through the user's own phone, so newer data can still be missing"`
	Missing  []string          `json:"missing" jsonschema:"fields that are null because the app shows no value"`
	Raw      map[string]string `json:"raw,omitzero" jsonschema:"the texts on screen behind the numbers"`
}

func newReading() reading { return reading{Missing: []string{}, Raw: map[string]string{}} }

// num keeps text in raw and returns it as a number, or nil plus an entry in missing.
func (r *reading) num(field, text string, parse func(string) (float64, bool)) *float64 {
	if text != "" {
		r.Raw[field] = text
		if v, ok := parse(text); ok {
			return &v
		}
	}
	r.Missing = append(r.Missing, field)
	return nil
}

// English formats only, because the phone's language is English: 0,32 is refused, not read as 32.
var enNumber = regexp.MustCompile(`^-?(\d+|\d{1,3}(,\d{3})+)(\.\d+)?$`)

func parseNumber(s string) (float64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), "−", "-")
	if !enNumber.MatchString(s) {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", ""), 64)
	return v, err == nil
}

var amountRe = regexp.MustCompile(`^(\S+)\s*(\S*)$`)

// withUnit reads "154 kcal" and refuses any other unit.
func withUnit(unit string) func(string) (float64, bool) {
	return func(s string) (float64, bool) {
		m := amountRe.FindStringSubmatch(s)
		if m == nil || m[2] != unit {
			return 0, false
		}
		return parseNumber(m[1])
	}
}

var clockRe = regexp.MustCompile(`^(\d+):(\d{2}):(\d{2})$`)

func parseClock(s string) (float64, bool) { // 00:23:19
	m := clockRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	return float64(atoi(m[1])*3600 + atoi(m[2])*60 + atoi(m[3])), true
}

var paceRe = regexp.MustCompile(`^(\d+)'(\d{2})(?:''|"|″)(?:\s*/km)?$`)

func parsePace(s string) (float64, bool) { // 18'48'' /km
	m := paceRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	return float64(atoi(m[1])*60 + atoi(m[2])), true
}

func isFoodDay(d Day) bool { return len(d.Items) > 0 }

// after returns the text following the first visible label.
func after(ns []Node, label string) string {
	i := slices.IndexFunc(ns, func(n Node) bool { return n.Text == label && n.Visible() })
	if i < 0 || i+1 >= len(ns) {
		return ""
	}
	return ns[i+1].Text
}

func byID(ns []Node, id string) (Node, bool) {
	i := slices.IndexFunc(ns, func(n Node) bool { return n.ID == id && n.Visible() })
	if i < 0 {
		return Node{}, false
	}
	return ns[i], true
}

// still waits until two reads in a row agree and ok accepts them.
func (p *Phone) still(ctx context.Context, what string, limit time.Duration, ok func([]Node) bool) ([]Node, error) {
	var last []Node
	return p.waitFor(ctx, what, limit, func(ns []Node) bool {
		same := slices.Equal(ns, last)
		last = ns
		return same && ok(ns)
	})
}

// goToday opens the Today tab from wherever Huawei Health is.
func (p *Phone) goToday(ctx context.Context) error {
	p.results = nil
	if err := p.Unlock(ctx); err != nil {
		return err
	}
	for range 8 { // pages of the app have a back arrow, its home screen has none
		ns, err := p.Dump(ctx)
		if err != nil || !(has(ns, "Go back") || has(ns, "Back")) {
			break
		}
		if err := p.Key(ctx, "back"); err != nil {
			return err
		}
		_, _ = p.waitFor(ctx, "another page", 2*time.Second, func(now []Node) bool { return !slices.Equal(now, ns) })
	}
	_, err := p.openHome(ctx)
	return err
}

var lastSyncRe = regexp.MustCompile(`^Last synced: (\d+/\d+/\d+ \d+:\d+ [AP]M)$`)

func shownSync(ns []Node) (time.Time, bool) {
	n, _ := byID(ns, "last_sync_time_tv")
	m := lastSyncRe.FindStringSubmatch(strings.Join(strings.Fields(n.Text), " "))
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("1/2/2006 3:04 PM", m[1], time.Local)
	return t, err == nil
}

const syncEvery = 5 * time.Minute

// sync reads when the phone last synced, and syncs first when that is a while
// ago. A failure only leaves last_sync empty or old. It starts and ends on the Today tab.
func (p *Phone) sync(ctx context.Context, r *reading) error {
	if time.Since(p.synced) > syncEvery {
		if err := p.syncNow(ctx); err != nil {
			p.log.Warn("sync", "err", redact(err))
		}
		if err := p.goToday(ctx); err != nil {
			return err
		}
	}
	if p.synced.IsZero() {
		r.Missing = append(r.Missing, "last_sync")
	} else {
		s := p.synced.Format(time.RFC3339)
		r.LastSync = &s
	}
	return nil
}

func (p *Phone) syncNow(ctx context.Context) error {
	ns, err := p.Dump(ctx)
	if err != nil {
		return err
	}
	if err := p.tapText(ctx, ns, "Me"); err != nil {
		return err
	}
	for try := 0; ; try++ {
		if ns, err = p.still(ctx, `the "Me" tab`, 8*time.Second, func(ns []Node) bool { return has(ns, "My data") || has(ns, "Settings") }); err != nil {
			return err
		}
		if n, ok := find(ns, "Settings"); ok && n.Bottom < 1430 {
			if err := p.Tap(ctx, n.X(), n.Y()); err != nil {
				return err
			}
			break
		}
		if try == 3 {
			return errors.New(`no "Settings" on the Me tab`)
		}
		if err := p.Swipe(ctx, 360, 1200, 360, 600, 400); err != nil {
			return err
		}
	}
	ns, err = p.waitFor(ctx, `"Last synced"`, 8*time.Second, func(ns []Node) bool { _, ok := shownSync(ns); return ok })
	if err != nil {
		return err
	}
	old, _ := shownSync(ns)
	p.synced = old
	if time.Since(old) < syncEvery {
		return nil
	}
	button, ok := find(ns, "SYNC")
	if !ok {
		return errors.New(`no "SYNC" button`)
	}
	if err := p.Tap(ctx, button.X(), button.Y()); err != nil {
		return err
	}
	_, err = p.waitFor(ctx, "the sync to finish", 20*time.Second, func(ns []Node) bool {
		t, ok := shownSync(ns)
		if ok && t.After(old) {
			p.synced = t
			return has(ns, "SYNC") // it shows a percentage while it runs
		}
		return false
	})
	return err
}

type DailySummary struct {
	Date string `json:"date"`
	reading
	Steps           *float64 `json:"steps"`
	DistanceKm      *float64 `json:"distance_km"`
	ClimbedM        *float64 `json:"climbed_m"`
	ActiveKcal      *float64 `json:"active_kcal"`
	ActiveGoalKcal  *float64 `json:"active_goal_kcal"`
	ExerciseMin     *float64 `json:"exercise_min"`
	ExerciseGoalMin *float64 `json:"exercise_goal_min"`
	StandH          *float64 `json:"stand_h"`
	StandGoalH      *float64 `json:"stand_goal_h"`
	BurnedKcal      *float64 `json:"burned_kcal"`
	BurnedGoalKcal  *float64 `json:"burned_goal_kcal"`
	EatenKcal       *float64 `json:"eaten_kcal"`
	EatenGoalKcal   *float64 `json:"eaten_goal_kcal"`
	DeficitKcal     *float64 `json:"deficit_kcal"`
	CarbsG          *float64 `json:"carbs_g"`
	ProteinG        *float64 `json:"protein_g"`
	FatG            *float64 `json:"fat_g"`
}

// DailySummary reads the Activity records page and the Calorie records page of one day.
func (p *Phone) DailySummary(ctx context.Context, date string) (DailySummary, error) {
	s := DailySummary{Date: date, reading: newReading()}
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return s, errors.New("date must be YYYY-MM-DD")
	}
	today, _ := time.Parse(time.DateOnly, time.Now().Format(time.DateOnly))
	if ago := today.Sub(day); ago < 0 || ago > 31*24*time.Hour {
		return s, errors.New("date must be today or one of the 31 days before")
	}
	if err := p.goToday(ctx); err != nil {
		return s, err
	}
	if err := p.sync(ctx, &s.reading); err != nil {
		return s, err
	}
	ns, err := p.activityDay(ctx, day)
	if err != nil {
		return s, err
	}
	s.readActivity(ns)
	if err := p.goToday(ctx); err != nil {
		return s, err
	}
	d, ns, err := p.openDay(ctx, date)
	if err != nil {
		return s, err
	}
	s.readCalories(ns, isFoodDay(d))
	return s, nil
}

const activityDate = "Monday, January 2, 2006"

// activityDay opens the Activity records page of day.
func (p *Phone) activityDay(ctx context.Context, day time.Time) ([]Node, error) {
	ns, err := p.Dump(ctx)
	for try := 0; err == nil && try < 5 && !has(ns, "Activity records"); try++ { // the tab can be scrolled down
		if err = p.Swipe(ctx, 360, 500, 360, 1200, 400); err == nil {
			sleep(ctx, 500*time.Millisecond)
			ns, err = p.Dump(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := p.tapText(ctx, ns, "Activity records"); err != nil {
		return nil, err
	}
	shown := func(ns []Node) string { n, _ := byID(ns, "tv_active_record_date"); return n.Text }
	want := day.Format(activityDate)
	label := day.Format("Monday, January 2") // the day in the week strip, today with " Today" behind it
	limit := time.Now().Add(30 * time.Second)
	for time.Now().Before(limit) && ctx.Err() == nil {
		ns, err = p.still(ctx, `the date on "Activity records"`, 10*time.Second, func(ns []Node) bool {
			_, tip := byID(ns, "pop_close_tips")
			return tip || shown(ns) != ""
		})
		if err != nil {
			return nil, err
		}
		now := shown(ns)
		next, ok := byID(ns, "pop_close_tips") // a "goal reached" note covers the page
		if !ok && now == want {
			sleep(ctx, 1200*time.Millisecond) // the date changes before the values do
			return p.still(ctx, "the activity of "+want, 10*time.Second, func(ns []Node) bool {
				_, ok := byID(ns, "htv_item_content")
				return ok && shown(ns) == want
			})
		}
		if !ok {
			i := slices.IndexFunc(ns, func(n Node) bool {
				return n.Visible() && n.ID == "" && (n.Text == label || strings.HasPrefix(n.Text, label+" "))
			})
			if i >= 0 {
				next, ok = ns[i], true
			} else {
				next, ok = find(ns, "Previous week")
			}
		}
		if !ok {
			return nil, errors.New(`unexpected screen: no "Previous week"`)
		}
		if err := p.Tap(ctx, next.X(), next.Y()); err != nil {
			return nil, err
		}
		_, _ = p.waitFor(ctx, "another day", 3*time.Second, func(ns []Node) bool { return shown(ns) != now })
	}
	return nil, errors.New("unexpected screen: could not get to " + want)
}

var ofGoal = regexp.MustCompile(`^([\d,]+)/([\d,]+) (kcal|min|h)$`)

// readActivity fills the activity fields. Steps and rings that are all zero
// mean a day without data.
func (s *DailySummary) readActivity(ns []Node) {
	rings, units := map[string][]string{}, map[string]string{}
	for i, n := range ns {
		if i == 0 {
			continue
		}
		if n.ID == "htv_item_content" && ns[i-1].ID == "htv_item_title" {
			if m := ofGoal.FindStringSubmatch(n.Text); m != nil {
				rings[ns[i-1].Text+" "+m[3]] = m
			}
		}
		if strings.HasPrefix(n.ID, "unit_") {
			units[n.Text] = ns[i-1].Text
		}
	}
	zero := func(s string) bool { return s == "" || s == "0" || s == "0.00" || s == "--" }
	empty := zero(units["steps"]) && zero(units["km"])
	for _, m := range rings {
		empty = empty && zero(m[1])
	}
	ring := func(name, field, goalField string) (*float64, *float64) {
		m := rings[name]
		if m == nil {
			m = make([]string, 4)
		}
		value := m[1]
		if empty {
			value = ""
		}
		v, g := s.num(field, value, parseNumber), s.num(goalField, m[2], parseNumber)
		return v, g
	}
	if empty {
		units = nil
	}
	s.Steps = s.num("steps", units["steps"], parseNumber)
	s.DistanceKm = s.num("distance_km", units["km"], parseNumber)
	s.ClimbedM = s.num("climbed_m", units["m"], parseNumber)
	s.ActiveKcal, s.ActiveGoalKcal = ring("Move kcal", "active_kcal", "active_goal_kcal")
	s.ExerciseMin, s.ExerciseGoalMin = ring("Exercise min", "exercise_min", "exercise_goal_min")
	s.StandH, s.StandGoalH = ring("Stand h", "stand_h", "stand_goal_h")
}

var macroRe = regexp.MustCompile(`^(Carbohydrates|Proteins|Fat)([\d.,]+) ?g`)

// readCalories fills the calorie fields. Without any food the app shows 0
// eaten and counts everything burned as deficit; those stay null.
func (s *DailySummary) readCalories(ns []Node, food bool) {
	pair := func(label string) (value, goal string) { // label, value, "/", "2,468 kcal"
		i := slices.IndexFunc(ns, func(n Node) bool { return n.Text == label && n.Visible() })
		if i >= 0 && i+3 < len(ns) && ns[i+2].Text == "/" {
			return ns[i+1].Text, ns[i+3].Text
		}
		return "", ""
	}
	kcal := withUnit("kcal")
	burned, burnedGoal := pair("Total burned")
	eaten, eatenGoal := pair("Total consumed")
	deficit, macros := after(ns, "Calorie deficit"), map[string]string{}
	for _, n := range ns {
		if m := macroRe.FindStringSubmatch(n.Text); m != nil {
			macros[m[1]] = m[2] + " g"
		}
	}
	if !food {
		eaten, deficit, macros = "", "", nil
	}
	s.BurnedKcal = s.num("burned_kcal", burned, parseNumber)
	s.BurnedGoalKcal = s.num("burned_goal_kcal", burnedGoal, kcal)
	s.EatenKcal = s.num("eaten_kcal", eaten, parseNumber)
	s.EatenGoalKcal = s.num("eaten_goal_kcal", eatenGoal, kcal)
	s.DeficitKcal = s.num("deficit_kcal", deficit, parseNumber)
	s.CarbsG = s.num("carbs_g", macros["Carbohydrates"], withUnit("g"))
	s.ProteinG = s.num("protein_g", macros["Proteins"], withUnit("g"))
	s.FatG = s.num("fat_g", macros["Fat"], withUnit("g"))
}

// Workout is one row of the Exercise records list.
type Workout struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	Start      string   `json:"start"`
	DurationS  *float64 `json:"duration_s"`
	DistanceKm *float64 `json:"distance_km"`
	BurnedKcal *float64 `json:"burned_kcal"`
	AvgHR      *float64 `json:"avg_hr_bpm"`
	reading

	at time.Time
	y  int
}

type WorkoutList struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	LastSync *string   `json:"last_sync"`
	Workouts []Workout `json:"workouts"`
	Complete bool      `json:"complete" jsonschema:"false when time ran out before from was reached; ask again for the older days"`
}

// shortcut: two workouts that start in the same minute share an id, and get_workout opens the newer one.
const workoutID = "2006-01-02T15:04"

const rowID = "hw_show_health_running_history_child_item_"

var monthRe = regexp.MustCompile(`^([A-Z][a-z]+ \d{4}), `)

// workoutPage is what one screen of the list shows, newest first.
type workoutPage struct {
	rows      []Workout
	collapsed []Node // month headers with no rows under them
}

// parseWorkouts reads one screen of the list. Rows carry no year: it comes from
// the month header above them, kept in months across screens.
func parseWorkouts(ns []Node, months *[]time.Time) (workoutPage, error) {
	var page workoutPage
	var header *Node
	for i := 0; i < len(ns); i++ {
		n := ns[i]
		if n.ID == "first_item_title" {
			m := monthRe.FindStringSubmatch(n.Text)
			if m == nil {
				continue
			}
			t, err := time.Parse("January 2006", m[1])
			if err != nil {
				return page, err
			}
			if header != nil {
				page.collapsed = append(page.collapsed, *header)
			}
			header = &ns[i]
			if !slices.Contains(*months, t) {
				*months = append(*months, t)
			}
			continue
		}
		if n.ID != rowID+"chief_sport_type_text" {
			continue
		}
		header = nil
		f := map[string]string{}
		for j := i + 1; j < len(ns) && ns[j].ID != n.ID && ns[j].ID != "first_item_title"; j++ {
			if ns[j].Visible() {
				f[strings.TrimPrefix(ns[j].ID, rowID)] = ns[j].Text
			}
		}
		if f["date"] == "" || f["left_date_text"] == "" || f["center_text"] == "" {
			continue // cut off at the edge, the next screen shows it whole
		}
		clock := strings.Join(strings.Fields(f["left_date_text"]), " ")
		md, err := time.Parse("January 2 3:04 PM", f["date"]+" "+clock)
		if err != nil {
			return page, fmt.Errorf("unexpected screen: cannot read the workout date %q", f["date"]+" "+clock)
		}
		year := 0
		for _, t := range slices.Backward(*months) {
			if t.Month() == md.Month() {
				year = t.Year()
				break
			}
		}
		if year == 0 {
			return page, fmt.Errorf("unexpected screen: no month header for %q", f["date"])
		}
		w := Workout{Type: n.Text, reading: newReading(), y: n.Y(),
			at: time.Date(year, md.Month(), md.Day(), md.Hour(), md.Minute(), 0, 0, time.Local)}
		w.ID, w.Start = w.at.Format(workoutID), w.at.Format(time.RFC3339)
		main := strings.TrimSpace(f["chief_sport_data_text"] + " " + f["chief_sport_data_unit"])
		w.Raw["main"] = main
		w.Raw["right"] = strings.TrimSpace(f["right_text"] + " " + f["hw_health_sport_item_accessory_sport_data_unit"])
		w.DurationS = w.num("duration_s", f["center_text"], parseClock)
		w.DistanceKm = w.num("distance_km", main, distanceKm(n.Text))
		w.Missing = append(w.Missing, "burned_kcal", "avg_hr_bpm") // not in the list
		page.rows = append(page.rows, w)
	}
	if header != nil {
		page.collapsed = append(page.collapsed, *header)
	}
	return page, nil
}

// distanceKm reads km, and metres for swims. The metres of a dive are its depth.
func distanceKm(sport string) func(string) (float64, bool) {
	return func(s string) (float64, bool) {
		if v, ok := withUnit("km")(s); ok {
			return v, true
		}
		v, ok := withUnit("m")(s)
		return v / 1000, ok && strings.Contains(strings.ToLower(sport), "swim")
	}
}

const (
	scrollOn = iota
	openMonth
	listDone
)

// nextMonth decides how the scan goes on. Older months are folded: collapsed
// holds the headers on screen without rows, newest first.
func nextMonth(collapsed []Node, opened map[string]bool, first, last time.Time, end bool) (Node, int) {
	for i, n := range collapsed {
		if i == len(collapsed)-1 && n.Bottom > 1100 && !end {
			break // its rows may just be below the edge
		}
		m := monthRe.FindStringSubmatch(n.Text)
		if m == nil {
			continue
		}
		t, err := time.Parse("January 2006", m[1])
		switch {
		case err != nil || t.After(last) || opened[n.Text]:
		case t.Before(first):
			return n, listDone
		default:
			return n, openMonth
		}
	}
	if end {
		return Node{}, listDone
	}
	return Node{}, scrollOn
}

// scanWorkouts goes down the Exercise records list from the newest workout to
// from, opening only the months up to to, and stops early when visit returns true. visit sees each workout once,
// while its row is on screen. complete is false when time ran out.
func (p *Phone) scanWorkouts(ctx context.Context, from, to time.Time, visit func(Workout) bool) (complete bool, err error) {
	if err := p.tapCard(ctx, "Exercise records"); err != nil {
		return false, err
	}
	isList := func(ns []Node) bool { _, ok := byID(ns, "sport_text"); return ok }
	ns, err := p.still(ctx, `the "Exercise records" list`, 15*time.Second, func(ns []Node) bool {
		_, month := byID(ns, "first_item_title")
		return isList(ns) && month
	})
	if err != nil {
		return false, err
	}
	if n, _ := byID(ns, "sport_text"); n.Text != "All" {
		return false, fmt.Errorf(`unexpected screen: the list is filtered to %q, not "All"`, n.Text)
	}
	var months []time.Time
	seen, opened := map[string]bool{}, map[string]bool{}
	monthOf := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }
	for end := false; ; {
		page, err := parseWorkouts(ns, &months)
		if err != nil {
			return false, err
		}
		for _, w := range page.rows {
			if w.at.Before(from) {
				return true, nil
			}
			key := w.ID + w.Type + w.Raw["duration_s"]
			if !seen[key] {
				seen[key] = true
				if visit(w) {
					return true, nil
				}
			}
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < 25*time.Second {
			return false, nil
		}
		month, action := nextMonth(page.collapsed, opened, monthOf(from), monthOf(to), end)
		if action == listDone {
			return true, nil
		}
		if action == openMonth {
			opened[month.Text] = true
			if err := p.Tap(ctx, month.X(), month.Y()); err != nil {
				return false, err
			}
			sleep(ctx, 500*time.Millisecond)
		} else {
			if err := p.Swipe(ctx, 360, 1300, 360, 600, 500); err != nil {
				return false, err
			}
		}
		next, err := p.still(ctx, `the "Exercise records" list`, 8*time.Second, isList)
		if err != nil {
			return false, err
		}
		end = action == scrollOn && slices.Equal(next, ns)
		ns = next
	}
}

// ListWorkouts returns the workouts of from..to, newest first.
func (p *Phone) ListWorkouts(ctx context.Context, from, to string) (WorkoutList, error) {
	l := WorkoutList{From: from, To: to, Workouts: []Workout{}}
	a, err1 := time.ParseInLocation(time.DateOnly, from, time.Local)
	b, err2 := time.ParseInLocation(time.DateOnly, to, time.Local)
	if err1 != nil || err2 != nil || b.Before(a) {
		return l, errors.New("from and to must be YYYY-MM-DD, from not after to")
	}
	if err := p.goToday(ctx); err != nil {
		return l, err
	}
	r := newReading()
	if err := p.sync(ctx, &r); err != nil {
		return l, err
	}
	l.LastSync = r.LastSync
	var err error
	l.Complete, err = p.scanWorkouts(ctx, a, b, func(w Workout) bool {
		if w.at.Before(b.AddDate(0, 0, 1)) {
			w.LastSync = r.LastSync
			l.Workouts = append(l.Workouts, w)
		}
		return false
	})
	return l, err
}

type Split struct {
	Km    int      `json:"km"`
	PaceS *float64 `json:"pace_s_per_km"`
}

type WorkoutDetail struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Start string `json:"start"`
	reading
	DurationS      *float64            `json:"duration_s"`
	DistanceKm     *float64            `json:"distance_km"`
	BurnedKcal     *float64            `json:"burned_kcal" jsonschema:"the watch's estimate, not a measurement"`
	AvgHR          *float64            `json:"avg_hr_bpm"`
	MaxHR          *float64            `json:"max_hr_bpm"`
	ZonesMin       map[string]*float64 `json:"hr_zones_min,omitzero" jsonschema:"null for a zone shown as less than 1 minute"`
	RecoveryDrop   *float64            `json:"hr_recovery_drop_bpm" jsonschema:"the app's own figure, not start minus end"`
	RecoveryStart  *float64            `json:"hr_recovery_start_bpm"`
	RecoveryEnd    *float64            `json:"hr_recovery_end_bpm"`
	AvgPaceS       *float64            `json:"avg_pace_s_per_km"`
	AvgSpeed       *float64            `json:"avg_speed_kmh"`
	AvgCadence     *float64            `json:"avg_cadence_spm"`
	MaxCadence     *float64            `json:"max_cadence_spm"`
	AvgStrideCm    *float64            `json:"avg_stride_cm"`
	Steps          *float64            `json:"steps"`
	ElevationGainM *float64            `json:"elevation_gain_m"`
	DescentM       *float64            `json:"descent_m"`
	MinElevationM  *float64            `json:"min_elevation_m"`
	MaxElevationM  *float64            `json:"max_elevation_m"`
	VO2Max         *float64            `json:"vo2max"`
	Splits         []Split             `json:"splits" jsonschema:"full kilometres only"`
}

const workoutDate = "January 2, 2006 at 3:04 PM"

// GetWorkout opens one workout and reads its Pace, Charts and Details tabs.
func (p *Phone) GetWorkout(ctx context.Context, id string) (WorkoutDetail, error) {
	at, err := time.ParseInLocation(workoutID, id, time.Local)
	if err != nil {
		return WorkoutDetail{}, errors.New("id must be one from list_workouts")
	}
	if err := p.goToday(ctx); err != nil {
		return WorkoutDetail{}, err
	}
	r := newReading()
	if err := p.sync(ctx, &r); err != nil {
		return WorkoutDetail{}, err
	}
	var row *Workout
	complete, err := p.scanWorkouts(ctx, at, at, func(w Workout) bool {
		if w.ID == id {
			row = &w
		}
		return row != nil
	})
	if err != nil {
		return WorkoutDetail{}, err
	}
	if row == nil {
		if !complete {
			return WorkoutDetail{}, errors.New("time ran out before the list reached that workout")
		}
		return WorkoutDetail{}, errors.New("there is no workout with this id in the list")
	}
	if err := p.Tap(ctx, 300, row.y); err != nil {
		return WorkoutDetail{}, err
	}
	want := at.Format(workoutDate)
	tab := func(ns []Node, name string) (Node, bool) {
		i := slices.IndexFunc(ns, func(n Node) bool { return n.Text == name && n.Visible() && n.Top > 180 && n.Bottom < 300 })
		if i < 0 {
			return Node{}, false
		}
		return ns[i], true
	}
	isNote := func(ns []Node) bool { _, ok := byID(ns, "dialog_one_btn"); return ok }
	open := func(ns []Node) bool { _, ok := tab(ns, "Details"); return ok }
	ns, err := p.still(ctx, `the workout with a "Details" tab`, 15*time.Second, func(ns []Node) bool { return isNote(ns) || open(ns) })
	if err != nil {
		return WorkoutDetail{}, err
	}
	if isNote(ns) { // "this workout was auto-detected", OK only closes it
		n, _ := byID(ns, "dialog_one_btn")
		if err := p.Tap(ctx, n.X(), n.Y()); err != nil {
			return WorkoutDetail{}, err
		}
		if ns, err = p.still(ctx, `the workout with a "Details" tab`, 10*time.Second, func(ns []Node) bool { return !isNote(ns) && open(ns) }); err != nil {
			return WorkoutDetail{}, err
		}
	}

	// read shows a tab and hands over every screen of it.
	read := func(name string, screens int, each func([]Node)) error {
		n, ok := tab(ns, name)
		if !ok {
			return nil // not every sport has it
		}
		if err := p.Tap(ctx, n.X(), n.Y()); err != nil {
			return err
		}
		sleep(ctx, 700*time.Millisecond)
		var last []Node
		for range screens {
			now, err := p.still(ctx, fmt.Sprintf("the %s tab", name), 8*time.Second, open)
			if err != nil {
				return err
			}
			if slices.Equal(now, last) {
				break
			}
			each(now)
			last = now
			if err := p.Swipe(ctx, 360, 1300, 360, 600, 500); err != nil {
				return err
			}
		}
		return nil
	}
	details, charts, splits := map[string]string{}, map[string]string{}, map[int]string{}
	checked := false
	if err := read("Details", 3, func(ns []Node) {
		checked = checked || slices.ContainsFunc(ns, func(n Node) bool { return strings.Join(strings.Fields(n.Text), " ") == want })
		readDetails(ns, details)
	}); err != nil {
		return WorkoutDetail{}, err
	}
	if !checked && len(details) > 0 {
		return WorkoutDetail{}, fmt.Errorf("unexpected screen: the page does not show %q", want)
	}
	if err := read("Charts", 6, func(ns []Node) { readCharts(ns, charts) }); err != nil {
		return WorkoutDetail{}, err
	}
	if err := read("Pace", 8, func(ns []Node) { readSplits(ns, splits) }); err != nil {
		return WorkoutDetail{}, err
	}
	d := newDetail(*row, details, charts, splits)
	d.LastSync = r.LastSync
	return d, nil
}

var detailLabels = []string{"Duration", "Total calories", "Avg pace", "Avg speed", "Avg cadence", "Avg stride", "Steps",
	"Avg heart rate", "Elevation gain", "Total descent", "VO2Max", "Recovery time", "Aerobic training stress"}

var detailUnits = []string{"kcal", "/km", "km/h", "steps/min", "cm", "steps", "bpm", "m", "ml/kg/min"}

// readDetails adds "label: value unit" of the Details tab to out.
func readDetails(ns []Node, out map[string]string) {
	put := func(label string, i int) {
		if i >= len(ns) || out[label] != "" || slices.Contains(detailLabels, ns[i].Text) || !ns[i].Visible() {
			return
		}
		out[label] = ns[i].Text
		if i+1 < len(ns) && (slices.Contains(detailUnits, ns[i+1].Text) || ns[i+1].ID == "track_detail_show_speed_unit") {
			out[label] += " " + ns[i+1].Text
		}
	}
	for i, n := range ns {
		if n.ID == "track_detail_show_speed" {
			put("Distance", i)
		} else if slices.Contains(detailLabels, n.Text) {
			put(n.Text, i+1)
		}
	}
}

// readCharts adds the figures above each chart, e.g. "Heart rate Maximum: 152",
// and the zones, e.g. "zone Aerobic: 5 min". The curves themselves have no text.
func readCharts(ns []Node, out map[string]string) {
	section, left, right, zone := "", "", "", ""
	put := func(k, v string) {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	for _, n := range ns {
		switch n.ID {
		case "text_curve_title":
			section, left, right = n.Text, "", ""
		case "text_track_detail_left_title":
			left = n.Text
		case "text_track_detail_right_title":
			right = n.Text
		case "text_track_detail_left_value":
			if section != "" && left != "" {
				put(section+" "+left, n.Text)
			}
		case "text_track_detail_right_value":
			if section != "" && right != "" {
				put(section+" "+right, n.Text)
			}
		case "ring_chart_legend_title":
			zone = n.Text
		case "ring_chart_item_value":
			if zone != "" {
				put("zone "+zone, n.Text)
			}
		}
	}
}

// readSplits adds the pace of each full kilometre. The last, shorter one has no pace on its row.
func readSplits(ns []Node, out map[int]string) {
	for i, n := range ns {
		if n.ID == "listview_id" && i > 0 && ns[i-1].ID == "listview_value" && numberRe.MatchString(n.Text) {
			out[atoi(n.Text)] = ns[i-1].Text
		}
	}
}

func newDetail(row Workout, details, charts map[string]string, splits map[int]string) WorkoutDetail {
	d := WorkoutDetail{ID: row.ID, Type: row.Type, Start: row.Start, reading: newReading(), ZonesMin: map[string]*float64{}, Splits: []Split{}}
	or := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	d.DurationS = d.num("duration_s", or(details["Duration"], row.Raw["duration_s"]), parseClock)
	d.DistanceKm = d.num("distance_km", or(details["Distance"], row.Raw["main"]), distanceKm(row.Type))
	d.BurnedKcal = d.num("burned_kcal", details["Total calories"], withUnit("kcal"))
	d.AvgHR = d.num("avg_hr_bpm", details["Avg heart rate"], withUnit("bpm"))
	d.MaxHR = d.num("max_hr_bpm", charts["Heart rate Maximum"], parseNumber)
	for k, v := range charts {
		if name, ok := strings.CutPrefix(k, "zone "); ok {
			key := strings.ReplaceAll(strings.ToLower(name), "-", "_")
			d.ZonesMin[key] = d.num("hr_zones_min."+key, v, withUnit("min"))
		}
	}
	if len(d.ZonesMin) == 0 {
		d.Missing = append(d.Missing, "hr_zones_min")
	}
	d.RecoveryDrop = d.num("hr_recovery_drop_bpm", charts["Heart rate recovery Dropped"], parseNumber)
	start, end, _ := strings.Cut(charts["Heart rate recovery Start/End"], "/")
	d.RecoveryStart = d.num("hr_recovery_start_bpm", start, parseNumber)
	d.RecoveryEnd = d.num("hr_recovery_end_bpm", end, parseNumber)
	d.AvgPaceS = d.num("avg_pace_s_per_km", details["Avg pace"], parsePace)
	d.AvgSpeed = d.num("avg_speed_kmh", details["Avg speed"], withUnit("km/h"))
	d.AvgCadence = d.num("avg_cadence_spm", details["Avg cadence"], withUnit("steps/min"))
	d.MaxCadence = d.num("max_cadence_spm", charts["Cadence Maximum"], parseNumber)
	d.AvgStrideCm = d.num("avg_stride_cm", details["Avg stride"], withUnit("cm"))
	d.Steps = d.num("steps", details["Steps"], withUnit("steps"))
	d.ElevationGainM = d.num("elevation_gain_m", details["Elevation gain"], withUnit("m"))
	d.DescentM = d.num("descent_m", details["Total descent"], withUnit("m"))
	d.MinElevationM = d.num("min_elevation_m", charts["Elevation Minimum"], parseNumber)
	d.MaxElevationM = d.num("max_elevation_m", charts["Elevation Maximum"], parseNumber)
	d.VO2Max = d.num("vo2max", details["VO2Max"], withUnit("ml/kg/min"))
	for km := 1; splits[km] != ""; km++ {
		v := d.num(fmt.Sprintf("splits.%d", km), splits[km], parsePace)
		d.Splits = append(d.Splits, Split{Km: km, PaceS: v})
	}
	if len(d.Splits) == 0 {
		d.Missing = append(d.Missing, "splits")
	}
	slices.Sort(d.Missing)
	return d
}
