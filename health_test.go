package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// screen builds nodes from ui_dump lines ("x,y [id] text"). The numbers are made up.
func screen(t *testing.T, dump string) []Node {
	t.Helper()
	var ns []Node
	for _, l := range strings.Split(strings.TrimSpace(dump), "\n") {
		pos, rest, _ := strings.Cut(strings.TrimSpace(l), " [")
		id, text, ok := strings.Cut(rest, "] ")
		var x, y int
		if _, err := fmt.Sscanf(pos, "%d,%d", &x, &y); err != nil || !ok {
			t.Fatalf("bad line %q", l)
		}
		ns = append(ns, Node{Text: text, ID: id, Left: x - 20, Right: x + 20, Top: y - 10, Bottom: y + 10})
	}
	return ns
}

func is(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s: got %v, want %v", name, got, want)
	}
}

func TestNumbersRefuseOtherFormats(t *testing.T) {
	for s, want := range map[string]float64{"2,495": 2495, "0.32": 0.32, "-315": -315, "1,234,567.5": 1234567.5} {
		if v, ok := parseNumber(s); !ok || v != want {
			t.Errorf("%q: got %v %v", s, v, ok)
		}
	}
	for _, s := range []string{"", "--", "0,32", "1.983,5", "12,34", "<1"} {
		if v, ok := parseNumber(s); ok {
			t.Errorf("%q was read as %v", s, v)
		}
	}
	if v, ok := parsePace("12'05'' /km"); !ok || v != 725 {
		t.Errorf("pace: %v %v", v, ok)
	}
}

const ringsPage = `359,216 [tv_active_record_date] Monday, March 2, 2026
493,449 [htv_item_title] Move
504,483 [htv_item_content] %s/400 kcal
507,535 [htv_item_title] Exercise
496,569 [htv_item_content] 0/30 min
495,621 [htv_item_title] Stand
485,655 [htv_item_content] 0/12 h
181,764 [distance] %s
229,764 [unit_distance] steps
539,764 [calories] %s
578,764 [unit_calories] km`

func TestDailySummary(t *testing.T) {
	s := DailySummary{reading: newReading()}
	s.readActivity(screen(t, fmt.Sprintf(ringsPage, "120", "3,210", "2.40")))
	calories := `342,668 [] Calorie deficit
359,715 [] -120
145,776 [] Total burned
89,816 [] 1,900
134,821 [] /
189,820 [] 2,400 kcal
584,776 [] Total consumed
510,816 [] 2,020
558,821 [] /
612,820 [] 1,950 kcal
153,887 [] Carbohydrates190 g34%
360,887 [] Proteins99 g18%
567,887 [] Fat101 g48%`
	s.readCalories(screen(t, calories), true)
	is(t, "steps", s.Steps, 3210)
	is(t, "km", s.DistanceKm, 2.4)
	is(t, "active", s.ActiveKcal, 120)
	is(t, "exercise", s.ExerciseMin, 0)
	is(t, "burned", s.BurnedKcal, 1900)
	is(t, "goal", s.BurnedGoalKcal, 2400)
	is(t, "eaten", s.EatenKcal, 2020)
	is(t, "deficit", s.DeficitKcal, -120)
	is(t, "protein", s.ProteinG, 99)
	if !slices.Equal(s.Missing, []string{"climbed_m"}) {
		t.Errorf("missing: %v", s.Missing)
	}

	none := DailySummary{reading: newReading()}
	none.readActivity(screen(t, fmt.Sprintf(ringsPage, "0", "0", "0.00")))
	none.readCalories(screen(t, strings.Replace(calories, "2,020", "0", 1)), false)
	if none.Steps != nil || none.ActiveKcal != nil || none.StandH != nil || none.EatenKcal != nil || none.DeficitKcal != nil || none.FatG != nil {
		t.Errorf("a day without data must be null: %+v", none)
	}
}

func row(y int, sport, date, clock, main, unit, dur string) string {
	return fmt.Sprintf(`202,%d [%[2]schief_sport_type_text] %[3]s
535,%[1]d [%[2]sdate] %[4]s
639,%[1]d [%[2]sleft_date_text] %[5]s
174,%[1]d [%[2]schief_sport_data_text] %[6]s
226,%[1]d [%[2]schief_sport_data_unit] %[7]s
312,%[1]d [%[2]scenter_text] %[8]s
410,%[1]d [%[2]sright_text] 10'00''
`, y, rowID, sport, date, clock, main, unit, dur)
}

func TestParseWorkouts(t *testing.T) {
	var months []time.Time
	first, err := parseWorkouts(screen(t, "360,440 [first_item_title] January 2026, 1.00 km (total)\n"+
		row(600, "Outdoor walk", "January 3", "12:05 PM", "1.00", "km", "00:10:00")+
		"360,800 [first_item_title] December 2025, 2 times\n"+
		"360,1000 [first_item_title] November 2025, 2 times\n"+
		row(1200, "Freedive", "November 30", "9:15 AM", "2.0", "m", "00:00:46")), &months)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.rows) != 2 || first.rows[0].ID != "2026-01-03T12:05" || first.rows[1].ID != "2025-11-30T09:15" {
		t.Fatalf("got %+v", first.rows)
	}
	is(t, "duration", first.rows[0].DurationS, 600)
	is(t, "distance", first.rows[0].DistanceKm, 1)
	if first.rows[1].DistanceKm != nil {
		t.Error("the depth of a dive is not a distance")
	}
	if len(first.collapsed) != 1 || !strings.HasPrefix(first.collapsed[0].Text, "December 2025") {
		t.Errorf("collapsed: %+v", first.collapsed)
	}
	// The next screen has no header for its first rows.
	next, err := parseWorkouts(screen(t, row(300, "Pool swim", "November 2", "7:00 PM", "500", "m", "00:20:00")), &months)
	if err != nil || len(next.rows) != 1 || next.rows[0].ID != "2025-11-02T19:00" {
		t.Fatalf("got %+v %v", next.rows, err)
	}
	is(t, "swim", next.rows[0].DistanceKm, 0.5)
}

func TestNextMonth(t *testing.T) {
	month := func(name string, y int) Node { return Node{Text: name + ", 2 times", Top: y - 20, Bottom: y + 20} }
	first := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	may, april, march, feb := month("May 2026", 300), month("April 2026", 500), month("March 2026", 700), month("February 2026", 900)
	check := func(name string, folded []Node, opened map[string]bool, end bool, text string, action int) {
		t.Helper()
		n, a := nextMonth(folded, opened, first, first.AddDate(0, 1, 0), end)
		if a != action || action == openMonth && n.Text != text {
			t.Errorf("%s: got %q %d", name, n.Text, a)
		}
	}
	check("skip newer months", []Node{may, april, march, feb}, nil, false, april.Text, openMonth)
	// The month opened before pushed the wanted one off the screen.
	check("wanted month below", []Node{may}, map[string]bool{}, false, "", scrollOn)
	check("next one", []Node{may, march, feb}, map[string]bool{april.Text: true}, false, march.Text, openMonth)
	check("older month reached", []Node{feb}, map[string]bool{}, false, "", listDone)
	low := month("March 2026", 1400)
	check("rows below the edge", []Node{low}, nil, false, "", scrollOn)
	check("last header of the list", []Node{low}, nil, true, low.Text, openMonth)
	check("end", nil, nil, true, "", listDone)
}

func TestWorkoutDetail(t *testing.T) {
	details, charts, splits := map[string]string{}, map[string]string{}, map[int]string{}
	readDetails(screen(t, `359,408 [track_detail_show_speed] 2.10
488,438 [track_detail_show_speed_unit] km
141,529 [] Duration
164,569 [] 00:20:30
486,529 [] Total calories
444,569 [] 140
500,573 [] kcal
145,651 [] Avg pace
144,691 [] 9'46''
218,695 [] /km
126,895 [] Steps
139,935 [] 2,345
216,939 [] steps
489,895 [] Avg heart rate`), details)
	readDetails(screen(t, `489,300 [] Avg heart rate
444,340 [] 118
502,340 [] bpm`), details)
	readCharts(screen(t, `113,334 [text_curve_title] Heart rate
201,402 [text_track_detail_left_title] Average
201,443 [text_track_detail_left_value] 118
519,402 [text_track_detail_right_title] Maximum
519,443 [text_track_detail_right_value] 140
393,943 [ring_chart_legend_title] Extreme
595,943 [ring_chart_item_value] <1 min
393,1096 [ring_chart_legend_title] Fat-burning
595,1096 [ring_chart_item_value] 12 min
177,1263 [text_curve_title] Heart rate recovery
201,1331 [text_track_detail_left_title] Dropped
201,1372 [text_track_detail_left_value] 21
519,1331 [text_track_detail_right_title] Start/End
519,1372 [text_track_detail_right_value] 130/109`), charts)
	// The top of the next screen has values whose title is gone.
	readCharts(screen(t, `519,301 [text_track_detail_right_value] 130/109
104,444 [text_curve_title] Cadence
519,507 [text_track_detail_right_title] Maximum
519,540 [text_track_detail_right_value] 131`), charts)
	readSplits(screen(t, `333,497 [listview_value] 9'40''
56,497 [listview_id] 1
333,539 [listview_value] 9'50''
56,539 [listview_id] 2
360,581 [tv_use_time] Less than 1 km 1'00''
66,581 [listview_id] 3`), splits)
	d := newDetail(Workout{Type: "Outdoor walk", reading: newReading()}, details, charts, splits)
	is(t, "distance", d.DistanceKm, 2.1)
	is(t, "duration", d.DurationS, 1230)
	is(t, "kcal", d.BurnedKcal, 140)
	is(t, "pace", d.AvgPaceS, 586)
	is(t, "steps", d.Steps, 2345)
	is(t, "avg hr", d.AvgHR, 118)
	is(t, "max hr", d.MaxHR, 140)
	is(t, "zone", d.ZonesMin["fat_burning"], 12)
	is(t, "drop", d.RecoveryDrop, 21)
	is(t, "end", d.RecoveryEnd, 109)
	is(t, "cadence", d.MaxCadence, 131)
	if v, ok := d.ZonesMin["extreme"]; !ok || v != nil {
		t.Error("less than a minute must be null, not 0")
	}
	if len(d.Splits) != 2 || *d.Splits[1].PaceS != 590 {
		t.Errorf("splits: %+v", d.Splits)
	}
	if !slices.Contains(d.Missing, "vo2max") {
		t.Errorf("missing: %v", d.Missing)
	}
}

func TestShownSync(t *testing.T) {
	got, ok := shownSync(screen(t, "229,369 [last_sync_time_tv] Last synced: 3/2/2026 9:34\u202fPM"))
	if !ok || got.Format("2006-01-02 15:04") != "2026-03-02 21:34" {
		t.Fatalf("got %v %v", got, ok)
	}
}

func TestLogHasNoHealthData(t *testing.T) {
	err := fmt.Errorf("%q: %w", `Ev "tipi" pilav`, errors.New("unexpected screen"))
	if got := redact(err); got != "[...]: unexpected screen" {
		t.Errorf("got %q", got)
	}
	if redact(nil) != nil {
		t.Error("nil must stay nil")
	}
}

// A failed call sends the zero value, and the schema refuses null for a map: the
// caller would see that complaint instead of the error.
func TestFailedCallHasNoNullMaps(t *testing.T) {
	for _, v := range []any{DailySummary{}, WorkoutList{}, WorkoutDetail{}} {
		b, err := json.Marshal(v)
		if err != nil || strings.Contains(string(b), `"raw":`) || strings.Contains(string(b), `"hr_zones_min":`) {
			t.Errorf("%T: %s %v", v, b, err)
		}
	}
}

// Null fields and the shared fields must be part of the tool's output.
func TestHealthToolSchemas(t *testing.T) {
	ctx := context.Background()
	a, b := mcp.NewInMemoryTransports()
	if _, err := newServer(NewPhone("x", "", slog.Default())).Connect(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l, err := c.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"get_daily_summary", "list_workouts", "get_workout"} {
		i := slices.IndexFunc(l.Tools, func(x *mcp.Tool) bool { return x.Name == name })
		if i < 0 || !l.Tools[i].Annotations.ReadOnlyHint {
			t.Fatalf("%s is not a read-only tool", name)
		}
		if s := fmt.Sprint(l.Tools[i].OutputSchema); !strings.Contains(s, "last_sync") || !strings.Contains(s, "null") {
			t.Errorf("%s: schema %s", name, s)
		}
	}
}
