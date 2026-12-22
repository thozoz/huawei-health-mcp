package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// shortcut: labels are matched in English, so the phone's language must stay
// English; add a label table if that ever changes.

const huaweiHealth = "com.huawei.health"

var mealNames = map[string]string{
	"breakfast": "Breakfast", "lunch": "Lunch", "dinner": "Dinner",
	"morning_snack": "Extra morning meal", "afternoon_snack": "Extra afternoon meal", "evening_snack": "Extra evening meal",
}

type Item struct {
	Meal   string `json:"meal"`
	Name   string `json:"name"`
	Amount string `json:"amount"`
	Kcal   int    `json:"kcal"`
}

type Day struct {
	Date  string `json:"date"`
	Total int    `json:"total_kcal"`
	Items []Item `json:"items"`
}

type Food struct {
	Name    string `json:"name"`
	Per100  int    `json:"kcal_per_100"`
	Unit    string `json:"unit"`
	x, y    int
	visible bool
}

var (
	dateRe    = regexp.MustCompile(`^(January|February|March|April|May|June|July|August|September|October|November|December) \d{1,2}, \d{4}$`)
	kcalRe    = regexp.MustCompile(`^([\d,]+) kcal$`)
	numberRe  = regexp.MustCompile(`^[\d,]+$`)
	per100Re  = regexp.MustCompile(`(?i)^([\d,]+) kcal ?/ ?100 ?(g|ml)$`)
	servingRe = regexp.MustCompile(`(?i)^Serving size:\s*([\d.,]+)\s*(g|ml)$`)
)

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.ReplaceAll(s, ",", ""))
	return n
}

func find(ns []Node, text string) (Node, bool) {
	i := slices.IndexFunc(ns, func(n Node) bool { return n.Text == text && n.Visible() })
	if i < 0 {
		return Node{}, false
	}
	return ns[i], true
}

func has(ns []Node, text string) bool { _, ok := find(ns, text); return ok }

func shownDate(ns []Node) (time.Time, bool) {
	i := slices.IndexFunc(ns, func(n Node) bool { return n.Visible() && dateRe.MatchString(n.Text) })
	if i < 0 {
		return time.Time{}, false
	}
	t, err := time.Parse("January 2, 2006", ns[i].Text)
	return t, err == nil
}

// parseDay reads the "Calorie records" page. Each food is name, amount, kcal;
// each meal header is name, "Recommended: ...", kcal.
func parseDay(ns []Node) (Day, error) {
	var d Day
	if !has(ns, "Calorie records") {
		return d, errors.New("not on the Calorie records page")
	}
	t, ok := shownDate(ns)
	if !ok {
		return d, errors.New("no date on the page")
	}
	d.Date = t.Format(time.DateOnly)
	d.Total = -1
	meal, sum, inLog := "", 0, false
	for i, n := range ns {
		switch {
		case n.Text == "Total consumed" && i+1 < len(ns) && numberRe.MatchString(ns[i+1].Text):
			d.Total = atoi(ns[i+1].Text)
		case n.Text == "Diet log":
			inLog = true
		case n.Text == "Select date":
			inLog = false
		}
		m := kcalRe.FindStringSubmatch(n.Text)
		if !inLog || m == nil || i < 2 {
			continue
		}
		if strings.HasPrefix(ns[i-1].Text, "Recommended") {
			meal = ns[i-2].Text
			continue
		}
		if meal == "" {
			return d, fmt.Errorf("food %q is outside any meal", ns[i-2].Text)
		}
		d.Items = append(d.Items, Item{Meal: meal, Name: ns[i-2].Text, Amount: ns[i-1].Text, Kcal: atoi(m[1])})
		sum += atoi(m[1])
	}
	if d.Total < 0 {
		return d, errors.New("no total on the page")
	}
	// While loading, the page shows the total and the list of different moments.
	if diff := d.Total - sum; diff < -len(d.Items) || diff > len(d.Items) {
		return d, fmt.Errorf(`total "%d" does not match the listed "%d" kcal`, d.Total, sum)
	}
	return d, nil
}

// foodTags are badges shown between a search result's name and its kcal.
var foodTags = []string{"Frequently recorded", "Saved", "Custom"}

func parseFoods(ns []Node) []Food {
	bottom := math.MaxInt
	if done, ok := find(ns, "Done"); ok {
		bottom = done.Top - 40 // the keyboard and the Done bar cover rows below
	}
	var out []Food
	for i, n := range ns {
		if m := per100Re.FindStringSubmatch(n.Text); m != nil && i > 0 {
			name := ns[i-1]
			if i > 1 && slices.Contains(foodTags, name.Text) {
				name = ns[i-2]
			}
			out = append(out, Food{Name: name.Text, Per100: atoi(m[1]), Unit: strings.ToLower(m[2]),
				x: name.X(), y: name.Y(), visible: name.Visible() && n.Visible() && n.Bottom < bottom})
		}
	}
	return out
}

func (p *Phone) waitFor(ctx context.Context, what string, limit time.Duration, ok func([]Node) bool) ([]Node, error) {
	deadline := time.Now().Add(limit)
	for {
		ns, err := p.Dump(ctx)
		if err == nil && ok(ns) {
			return ns, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			if err != nil {
				return ns, fmt.Errorf("waited for %s, but the screen could not be read: %w", what, err)
			}
			return ns, fmt.Errorf("unexpected screen: waited for %s", what)
		}
		sleep(ctx, 150*time.Millisecond)
	}
}

func (p *Phone) waitText(ctx context.Context, text string) ([]Node, error) {
	return p.waitFor(ctx, strconv.Quote(text), 15*time.Second, func(ns []Node) bool { return has(ns, text) })
}

func (p *Phone) tapText(ctx context.Context, ns []Node, text string) error {
	n, ok := find(ns, text)
	if !ok {
		return fmt.Errorf("unexpected screen: %q is not visible", text)
	}
	return p.Tap(ctx, n.X(), n.Y())
}

// settledDay reads until two reads in a row agree, because the page first
// shows an empty or stale day while it loads.
func (p *Phone) settledDay(ctx context.Context, date string) (Day, []Node, error) {
	var last string
	var err error
	deadline := time.Now().Add(20 * time.Second)
	for ctx.Err() == nil && time.Now().Before(deadline) {
		var ns []Node
		var d Day
		if ns, err = p.Dump(ctx); err == nil {
			d, err = parseDay(ns)
		}
		if err == nil && date != "" && d.Date != date {
			err = fmt.Errorf("page shows %s, not %s", d.Date, date)
		}
		if err != nil {
			last = ""
		} else if s := fmt.Sprint(d); s == last {
			return d, ns, nil
		} else {
			last = s
			if len(d.Items) == 0 { // looks the same as a day that is still loading
				sleep(ctx, 1300*time.Millisecond)
			}
		}
		sleep(ctx, 700*time.Millisecond)
	}
	if ctx.Err() != nil {
		return Day{}, nil, errors.New("ran out of time, the phone was slow; call again, it continues from the open page")
	}
	if err == nil {
		err = errors.New("the page keeps changing")
	}
	return Day{}, nil, fmt.Errorf("could not read the day: %w", err)
}

// dayAfter reads the day after a change until ok accepts it. The page can keep
// showing the old list for a while, and two equal reads do not rule that out.
func (p *Phone) dayAfter(ctx context.Context, date string, ok func(Day) bool) (Day, bool, error) {
	deadline := time.Now().Add(12 * time.Second)
	for {
		d, _, err := p.settledDay(ctx, date)
		if err != nil || ok(d) {
			return d, err == nil, err
		}
		p.log.Warn("the day does not show the change yet")
		if time.Now().After(deadline) || ctx.Err() != nil {
			return d, false, nil
		}
		sleep(ctx, 500*time.Millisecond)
	}
}

// openDay brings up the Calorie records page of date (YYYY-MM-DD).
func (p *Phone) openDay(ctx context.Context, date string) (Day, []Node, error) {
	want, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return Day{}, nil, errors.New("date must be YYYY-MM-DD")
	}
	if err := p.Unlock(ctx); err != nil {
		return Day{}, nil, err
	}
	if err := p.openRecords(ctx); err != nil {
		return Day{}, nil, err
	}
	hasDate := func(ns []Node) bool { _, ok := shownDate(ns); return ok }
	ns, err := p.waitFor(ctx, "the date", 15*time.Second, hasDate)
	if err != nil {
		return Day{}, nil, err
	}
	shown, _ := shownDate(ns)
	days := int(math.Round(want.Sub(shown).Hours() / 24))
	if days > 31 || days < -31 {
		return Day{}, nil, errors.New("date is more than 31 days from the shown day")
	}
	for days != 0 {
		label, step := "Next day", 1
		if days < 0 {
			label, step = "Previous day", -1
		}
		if err := p.tapText(ctx, ns, label); err != nil {
			return Day{}, nil, err
		}
		shown = shown.AddDate(0, 0, step)
		days -= step
		ns, err = p.waitFor(ctx, shown.Format(time.DateOnly), 15*time.Second, func(ns []Node) bool {
			t, ok := shownDate(ns)
			return ok && t.Equal(shown)
		})
		if err != nil {
			return Day{}, nil, err
		}
	}
	return p.settledDay(ctx, date)
}

func (p *Phone) openRecords(ctx context.Context) error {
	ns, err := p.Dump(ctx)
	if err == nil && (has(ns, "Quick add") || len(parseFoods(ns)) > 0) { // left on the add or search page by an earlier call
		p.leave(ctx)
		ns, err = p.Dump(ctx)
	}
	if err == nil && has(ns, "Calorie records") {
		return nil
	}
	if at, err := p.openHome(ctx); err != nil || at {
		return err
	}
	if err := p.tapCard(ctx, "Weight"); err != nil {
		return err
	}
	ns, err = p.waitFor(ctx, "the Weight page", 15*time.Second, func(ns []Node) bool { return has(ns, "Diet log") && has(ns, "Weight") })
	if err != nil {
		return err
	}
	if err := p.tapText(ctx, ns, "Diet log"); err != nil {
		return err
	}
	_, err = p.waitText(ctx, "Calorie records")
	return err
}

// openHome opens the Today tab. atRecords is true when the app came up on the
// Calorie records page instead.
func (p *Phone) openHome(ctx context.Context) (atRecords bool, err error) {
	if err := p.OpenApp(ctx, huaweiHealth); err != nil {
		return false, err
	}
	var ns []Node
	isHome := func(ns []Node) bool {
		return slices.ContainsFunc(ns, func(n Node) bool { return n.Text == "Exercise" && n.ID == "content" })
	}
	start := time.Now()
	waited, hung, restarted := false, false, false
	nextBack := start.Add(10 * time.Second) // a cold start needs time to finish
	for {
		sleep(ctx, 300*time.Millisecond)
		if ns, err = p.Dump(ctx); err == nil {
			if has(ns, "Calorie records") {
				return true, nil
			}
			if isHome(ns) {
				break
			}
			// "isn't responding" shows up when the phone has just booted.
			if i := slices.IndexFunc(ns, func(n Node) bool { return n.ID == "aerr_wait" }); i >= 0 {
				hung = waited
				waited = true
				if err := p.Tap(ctx, ns[i].X(), ns[i].Y()); err != nil {
					return false, err
				}
				nextBack = time.Now().Add(10 * time.Second)
			}
		}
		// Hung, or stuck on a page that back does not leave: start the app again.
		// Nothing is unsaved at this point.
		if !restarted && (hung || time.Since(start) > 25*time.Second) {
			p.log.Warn("starting Huawei Health again", "hung", hung)
			if _, err := p.sh(ctx, "am force-stop "+huaweiHealth); err != nil {
				return false, err
			}
			if err := p.OpenApp(ctx, huaweiHealth); err != nil {
				return false, err
			}
			restarted = true
			start = time.Now()
			nextBack = start.Add(10 * time.Second)
			continue
		}
		if time.Since(start) > 45*time.Second || ctx.Err() != nil {
			return false, errors.New("could not reach the Huawei Health home screen")
		}
		if time.Now().After(nextBack) {
			if err := p.Key(ctx, "back"); err != nil {
				return false, err
			}
			nextBack = time.Now().Add(2500 * time.Millisecond)
		}
	}
	for _, n := range ns {
		if n.ID == "content" && n.Text == "Today" {
			if err := p.Tap(ctx, n.X(), n.Y()); err != nil {
				return false, err
			}
			break
		}
	}
	return false, nil
}

// tapCard opens a card of the Today tab by its title.
func (p *Phone) tapCard(ctx context.Context, title string) error {
	for try := 0; ; try++ {
		sleep(ctx, 500*time.Millisecond)
		ns, err := p.Dump(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(ns, func(n Node) bool {
			return n.ID == "function_set_items_title" && n.Text == title && n.Top > 220 && n.Bottom < 1350
		})
		if i >= 0 {
			return p.Tap(ctx, ns[i].X(), ns[i].Y())
		}
		if try == 10 {
			return fmt.Errorf("no %s card on the Today page", title)
		}
		from, to := 1200, 700
		if try < 3 { // an earlier call can have left the page scrolled down
			from, to = 500, 1200
		}
		if err := p.Swipe(ctx, 360, from, 360, to, 400); err != nil {
			return err
		}
	}
}

// giveUp keeps the screen a call failed on for its error, then leaves it.
func (p *Phone) giveUp(ctx context.Context) {
	p.failed = p.look(ctx)
	p.leave(ctx)
}

// leave goes back to the Calorie records page. Huawei Health has already saved
// a food once its serving sheet was confirmed, so this does not undo it.
func (p *Phone) leave(ctx context.Context) {
	for range 5 {
		ns, err := p.Dump(ctx)
		if err != nil || has(ns, "Calorie records") {
			return
		}
		_ = p.Key(ctx, "back")
		// Pressing back again before the page changed would go one page too far.
		_, _ = p.waitFor(ctx, "another page", 2*time.Second, func(now []Node) bool { return !slices.Equal(now, ns) })
	}
}

// openAdd opens the add page ("Diet log" with a search box) for one meal.
func (p *Phone) openAdd(ctx context.Context, ns []Node, meal string) ([]Node, error) {
	label := meal
	if strings.HasPrefix(meal, "Extra ") {
		label = "Extra meal"
	}
	if err := p.tapText(ctx, ns, label); err != nil {
		return nil, err
	}
	if label == "Extra meal" {
		var option Node
		_, err := p.waitFor(ctx, "the extra meal menu", 10*time.Second, func(ns []Node) (ok bool) {
			option, ok = menuOption(ns, meal)
			return ok
		})
		if err != nil {
			return nil, err
		}
		if err := p.Tap(ctx, option.X(), option.Y()); err != nil {
			return nil, err
		}
	}
	isAdd := func(ns []Node) bool {
		return has(ns, "Quick add") && has(ns, "Enter food name") && has(ns, meal)
	}
	ns, err := p.waitFor(ctx, "the page of "+meal, 15*time.Second, func(ns []Node) bool { return isAdd(ns) || has(ns, "Add more") })
	if err != nil || isAdd(ns) {
		return ns, err
	}
	// A meal that already has foods opens its summary first.
	if err := p.tapText(ctx, ns, "Add more"); err != nil {
		return nil, err
	}
	return p.waitFor(ctx, "the add page of "+meal, 15*time.Second, isAdd)
}

// menuOption finds meal in the extra meal menu, which ends with Cancel. The day
// list behind the menu can hold the same text.
func menuOption(ns []Node, meal string) (Node, bool) {
	cancel, ok := find(ns, "Cancel")
	if !ok {
		return Node{}, false
	}
	i := slices.IndexFunc(ns, func(n Node) bool {
		return n.Text == meal && n.Visible() && n.Y() < cancel.Y() && cancel.Y()-n.Y() < 300
	})
	if i < 0 {
		return Node{}, false
	}
	return ns[i], true
}

// search types query on the add page and returns the results with their nodes.
func (p *Phone) search(ctx context.Context, ns []Node, query string) ([]Food, error) {
	if err := p.tapText(ctx, ns, "Enter food name"); err != nil {
		return nil, err
	}
	sleep(ctx, 1500*time.Millisecond)
	if err := p.TypeText(ctx, query); err != nil {
		return nil, err
	}
	ns, err := p.waitFor(ctx, "search results", 12*time.Second, func(ns []Node) bool {
		return slices.ContainsFunc(ns, func(n Node) bool { return n.Text == query }) && len(parseFoods(ns)) > 0
	})
	if err != nil {
		return nil, fmt.Errorf("no results for %q: %w", query, err)
	}
	return parseFoods(ns), nil
}

// openResults says which day and meal the search results on screen belong to.
type openResults struct {
	date, meal string
	day        Day
	at         time.Time
}

// SearchFood lists Huawei's foods for query. Nothing is saved. The results stay
// on screen so that a log_meal for the same day and meal can continue there.
func (p *Phone) SearchFood(ctx context.Context, query, meal, date string) ([]Food, error) {
	p.results = nil
	d, ns, err := p.openDay(ctx, date)
	if err != nil {
		return nil, err
	}
	if ns, err = p.openAdd(ctx, ns, meal); err != nil {
		return nil, err
	}
	foods, err := p.search(ctx, ns, query)
	if err != nil {
		p.giveUp(ctx)
		return nil, err
	}
	p.results = &openResults{date: date, meal: meal, day: d, at: time.Now()}
	return foods, nil
}

// resume finds food in the results a search_food left open. Those screens do
// not show the day, so anything unexpected means starting over instead.
func (p *Phone) resume(ctx context.Context, food, meal, date string) (Day, Food, bool) {
	r := p.results
	p.results = nil
	if r == nil || r.date != date || r.meal != meal || time.Since(r.at) > 3*time.Minute || p.Unlock(ctx) != nil {
		return Day{}, Food{}, false
	}
	ns, err := p.Dump(ctx)
	if err != nil || !has(ns, "Done") || hasServing(ns) {
		return Day{}, Food{}, false
	}
	foods := parseFoods(ns)
	i := slices.IndexFunc(foods, func(f Food) bool { return f.Name == food && f.visible })
	if i < 0 {
		return Day{}, Food{}, false
	}
	return r.day, foods[i], true
}

// errConfirmed marks errors after OK was tapped, which is when Huawei Health saves.
var errConfirmed = errors.New("PROBABLY SAVED, OK was already tapped; check list_meals before trying again")

// saveError makes a log_meal error start with whether the food was saved.
func saveError(err error) error {
	if errors.Is(err, errConfirmed) {
		return err
	}
	return fmt.Errorf("NOT SAVED, it stopped before OK was tapped: %w", err)
}

type LogResult struct {
	Saved   bool   `json:"saved"`
	Message string `json:"message"`
	Item    Item   `json:"item"`
	Day     Day    `json:"day"`
}

func amountText(grams int, unit string) string { return fmt.Sprintf("%d %s", grams, unit) }

// isWeight is true for the units grams are given in. Huawei writes both ml and mL.
func isWeight(unit string) bool { return strings.EqualFold(unit, "g") || strings.EqualFold(unit, "ml") }

// LogMeal saves one food. Huawei keeps one entry per food and meal: saving the
// same food again overwrites its amount, so that needs replace.
func (p *Phone) LogMeal(ctx context.Context, food string, grams int, meal, date string, replace bool) (LogResult, error) {
	var res LogResult
	var ns []Node
	var err error
	before, found, resumed := p.resume(ctx, food, meal, date)
	if !resumed {
		if before, ns, err = p.openDay(ctx, date); err != nil {
			return res, saveError(err)
		}
	}
	sameFood := func(it Item) bool { return it.Meal == meal && it.Name == food }
	if i := slices.IndexFunc(before.Items, sameFood); i >= 0 {
		old := before.Items[i]
		if number, unit, _ := strings.Cut(old.Amount, " "); number == strconv.Itoa(grams) && isWeight(unit) {
			return LogResult{Message: "already logged with this amount, nothing was changed. If the user ate it again, log the total amount with replace_amount", Item: old, Day: before}, nil
		}
		if !replace {
			return res, fmt.Errorf("%q is already in this meal with %q, and saving it again would overwrite that; to change it, send the new total amount with replace_amount", food, old.Amount)
		}
	}
	others := func(d Day) []Item { return slices.DeleteFunc(slices.Clone(d.Items), sameFood) }
	count := len(mealItems(Day{Items: others(before)}, meal)) + 1
	var item Item
	if resumed {
		item, err = p.saveFood(ctx, found, grams, meal, count)
	} else {
		item, err = p.addFood(ctx, ns, food, grams, meal, count)
	}
	if err != nil {
		p.giveUp(ctx)
		return res, saveError(err)
	}
	after, ok, err := p.dayAfter(ctx, date, func(d Day) bool {
		return countItem(d, item) == 1 && sameItems(others(before), others(d))
	})
	if err != nil {
		return res, fmt.Errorf("%w: the check afterwards failed: %w", errConfirmed, err)
	}
	if !ok {
		return res, fmt.Errorf("%w: the day does not look as expected after saving %q", errConfirmed, fmt.Sprint(item))
	}
	return LogResult{Saved: true, Message: "saved and verified on screen", Item: item, Day: after}, nil
}

func sameItems(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for _, it := range a {
		if countItem(Day{Items: a}, it) != countItem(Day{Items: b}, it) {
			return false
		}
	}
	return true
}

func countItem(d Day, it Item) int {
	n := 0
	for _, x := range d.Items {
		if x.Meal == it.Meal && x.Name == it.Name && x.Kcal == it.Kcal && strings.EqualFold(x.Amount, it.Amount) {
			n++
		}
	}
	return n
}

func (p *Phone) addFood(ctx context.Context, ns []Node, food string, grams int, meal string, count int) (Item, error) {
	ns, err := p.openAdd(ctx, ns, meal)
	if err != nil {
		return Item{}, err
	}
	foods, err := p.search(ctx, ns, food)
	if err != nil {
		return Item{}, err
	}
	i := slices.IndexFunc(foods, func(f Food) bool { return f.Name == food && f.visible })
	if i < 0 {
		return Item{}, fmt.Errorf("%q is not among the visible results; use an exact name from search_food", food)
	}
	return p.saveFood(ctx, foods[i], grams, meal, count)
}

// saveFood taps a food in the search results, sets the amount and saves it.
// count is how many foods the meal holds afterwards.
func (p *Phone) saveFood(ctx context.Context, food Food, grams int, meal string, count int) (_ Item, err error) {
	if err := p.Tap(ctx, food.x, food.y); err != nil {
		return Item{}, err
	}
	amount, kcal, err := p.enterAmount(ctx, food, meal, grams)
	if amount != "" { // OK was tapped, even if that tap returned an error
		defer func() {
			if err != nil {
				err = fmt.Errorf("%w: %w", errConfirmed, err)
			}
		}()
	}
	if err != nil {
		return Item{}, err
	}
	// The number on the basket goes up a moment after the sheet has closed.
	ns, err := p.waitFor(ctx, fmt.Sprintf("%d foods in the basket next to \"Done\"", count), 10*time.Second, func(ns []Node) bool {
		return !hasServing(ns) && basketCount(ns) >= count
	})
	if err != nil {
		return Item{}, err
	}
	if err := p.tapText(ctx, ns, "Done"); err != nil {
		return Item{}, err
	}
	// After a search, Done saves but returns to the add page, not to the day.
	saved := func(ns []Node) bool { return has(ns, "Quick add") || has(ns, "Calorie records") }
	if _, err := p.waitFor(ctx, "the add page after Done", 10*time.Second, saved); err != nil {
		return Item{}, err
	}
	p.leave(ctx)
	if _, err := p.waitText(ctx, "Calorie records"); err != nil {
		return Item{}, err
	}
	return Item{Meal: meal, Name: food.Name, Amount: amount, Kcal: kcal}, nil
}

// basketCount reads the number on the basket, left of Done, or -1.
func basketCount(ns []Node) int {
	count := -1
	done, ok := find(ns, "Done")
	for _, n := range ns {
		if ok && n.Visible() && numberRe.MatchString(n.Text) && n.X() < done.X() && max(n.Y()-done.Y(), done.Y()-n.Y()) < 60 {
			count = max(count, atoi(n.Text))
		}
	}
	return count
}

func hasServing(ns []Node) bool {
	return slices.ContainsFunc(ns, func(n Node) bool { return n.Visible() && servingRe.MatchString(n.Text) })
}

// sheetUnits returns the unit the amount is typed in and the g or ml tabs below it.
func sheetUnits(ns []Node) (current string, tabs []Node) {
	i := slices.IndexFunc(ns, func(n Node) bool { return n.Visible() && servingRe.MatchString(n.Text) })
	if i < 0 {
		return "", nil
	}
	for _, n := range ns[i+1:] {
		switch below := n.Y() - ns[i].Y(); {
		case !n.Visible() || below < 50 || below > 220:
		case below < 135:
			if !numberRe.MatchString(strings.ReplaceAll(n.Text, ".", "")) {
				current = n.Text
			}
		case isWeight(n.Text):
			tabs = append(tabs, n)
		}
	}
	return current, tabs
}

// enterAmount fills the serving sheet and confirms it only if the sheet shows
// exactly the wanted food, meal and amount. It returns the amount as Huawei writes
// it, which is empty when OK was not tapped.
func (p *Phone) enterAmount(ctx context.Context, food Food, meal string, grams int) (string, int, error) {
	// Two equal reads: while the sheet slides up, taps land on the wrong keys.
	var last []Node
	ns, err := p.waitFor(ctx, `the serving sheet to stop moving, with "Serving size: ... g or ml", the keypad and "OK"`, 10*time.Second, func(ns []Node) bool {
		still := slices.Equal(ns, last)
		last = ns
		return still && hasServing(ns) && has(ns, ".") && has(ns, "OK")
	})
	if err != nil {
		return "", 0, err
	}
	// Some foods start in cups or pieces.
	if unit, tabs := sheetUnits(ns); !isWeight(unit) {
		if len(tabs) == 0 {
			return "", 0, fmt.Errorf("unexpected screen: the amount is in %q and there is no g or ml to switch to", unit)
		}
		tab := tabs[max(0, slices.IndexFunc(tabs, func(n Node) bool { return strings.EqualFold(n.Text, food.Unit) }))]
		if err := p.Tap(ctx, tab.X(), tab.Y()); err != nil {
			return "", 0, err
		}
		ns, err = p.waitFor(ctx, fmt.Sprintf("the unit to change from %q to %q", unit, tab.Text), 8*time.Second, func(ns []Node) bool {
			now, _ := sheetUnits(ns)
			return now == tab.Text && has(ns, "OK")
		})
		if err != nil {
			return "", 0, err
		}
	}
	serving := ns[slices.IndexFunc(ns, func(n Node) bool { return n.Visible() && servingRe.MatchString(n.Text) })]
	ok, _ := find(ns, "OK")
	key := func(digit string) (Node, bool) {
		i := slices.IndexFunc(ns, func(n Node) bool {
			return n.Text == digit && n.Visible() && n.Top > serving.Bottom+150 && n.Right < ok.Left
		})
		if i < 0 {
			return Node{}, false
		}
		return ns[i], true
	}
	three, found := key("3")
	if !found {
		return "", 0, errors.New("unexpected screen: no keypad")
	}
	var cmd strings.Builder
	for range 6 { // the backspace key has no label: it sits above OK, beside 3
		fmt.Fprintf(&cmd, "input tap %d %d; ", ok.X(), three.Y())
	}
	for _, r := range strconv.Itoa(grams) {
		k, found := key(string(r))
		if !found {
			return "", 0, fmt.Errorf("unexpected screen: no key %c", r)
		}
		fmt.Fprintf(&cmd, "input tap %d %d; ", k.X(), k.Y())
	}
	if _, err := p.sh(ctx, cmd.String()); err != nil {
		return "", 0, err
	}
	var amount string
	last = nil // the calories can change a moment after the serving size
	ns, err = p.waitFor(ctx, fmt.Sprintf(`"Serving size: %d.0" for %q in %q`, grams, food.Name, meal), 8*time.Second, func(ns []Node) bool {
		still := slices.Equal(ns, last)
		last = ns
		return still && has(ns, food.Name) && has(ns, meal) && slices.ContainsFunc(ns, func(n Node) bool {
			m := servingRe.FindStringSubmatch(n.Text)
			if m == nil {
				return false
			}
			amount = amountText(grams, m[2])
			v, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
			return err == nil && v == float64(grams)
		})
	})
	if err != nil {
		return "", 0, err
	}
	i := slices.IndexFunc(ns, func(n Node) bool { return n.Text == "Calories" && n.Visible() })
	if i < 0 || i+1 >= len(ns) || !kcalRe.MatchString(ns[i+1].Text) {
		return "", 0, errors.New("unexpected screen: no calories on the serving sheet")
	}
	kcal := atoi(kcalRe.FindStringSubmatch(ns[i+1].Text)[1])
	return amount, kcal, p.tapText(ctx, ns, "OK")
}

// DeleteMeal removes one meal of a day, but only if it still holds exactly
// the foods the caller listed.
func (p *Phone) DeleteMeal(ctx context.Context, date, meal string, expect []Item) (Day, error) {
	d, ns, err := p.openDay(ctx, date)
	if err != nil {
		return d, err
	}
	items := mealItems(d, meal)
	if len(items) == 0 {
		return d, fmt.Errorf("%s of %s is already empty", meal, date)
	}
	if !slices.Equal(items, expect) {
		return d, fmt.Errorf("%s of %s changed since it was listed, nothing was deleted", meal, date)
	}
	if err := p.emptyMeal(ctx, ns, meal, items); err != nil {
		p.giveUp(ctx)
		return d, fmt.Errorf("%w; check list_meals to see what is left", err)
	}
	after, ok, err := p.dayAfter(ctx, date, func(now Day) bool {
		return len(mealItems(now, meal)) == 0 && len(now.Items) == len(d.Items)-len(items)
	})
	if err != nil {
		return d, err
	}
	if !ok {
		return after, fmt.Errorf("the page still shows %d foods in %s", len(mealItems(after, meal)), meal)
	}
	return after, nil
}

func mealItems(d Day, meal string) []Item {
	var out []Item
	for _, it := range d.Items {
		if it.Meal == meal {
			out = append(out, it)
		}
	}
	return out
}

func (p *Phone) emptyMeal(ctx context.Context, ns []Node, meal string, items []Item) error {
	ns, err := p.openAdd(ctx, ns, meal)
	if err != nil {
		return err
	}
	done, ok := find(ns, "Done")
	if !ok {
		return errors.New("unexpected screen: no Done bar")
	}
	if err := p.Tap(ctx, done.Left/2, done.Y()); err != nil { // the basket, left of Done
		return err
	}
	for left := len(items); left > 0; left-- {
		var row Node
		ns, err = p.waitFor(ctx, fmt.Sprintf("%d foods in the basket", left), 10*time.Second, func(ns []Node) bool {
			rows := basketRows(ns)
			if len(rows) != left {
				return false
			}
			row = rows[0]
			return true
		})
		if err != nil {
			return err
		}
		x, ok := find(ns, "Cancel")
		if !ok {
			return errors.New("unexpected screen: no basket")
		}
		if err := p.Tap(ctx, x.X()+14, row.Top-2); err != nil { // the trash icon at the row's end
			return err
		}
	}
	if ns, err = p.waitFor(ctx, "an empty basket", 10*time.Second, func(ns []Node) bool { return len(basketRows(ns)) == 0 && has(ns, "Recorded") }); err != nil {
		return err
	}
	if err := p.tapText(ctx, ns, "Cancel"); err != nil {
		return err
	}
	sleep(ctx, time.Second)
	if err := p.Key(ctx, "back"); err != nil {
		return err
	}
	_, err = p.waitText(ctx, "Calorie records")
	return err
}

var basketRe = regexp.MustCompile(`^[\d,]+ kcal/.+`)

// basketRows returns the "35 kcal/30 g" line of every food in the open basket.
func basketRows(ns []Node) []Node {
	i := slices.IndexFunc(ns, func(n Node) bool { return n.Text == "Recorded" && n.Visible() })
	if i < 0 {
		return nil
	}
	var out []Node
	// The page behind has the same kind of rows, but comes earlier in the dump.
	for _, n := range ns[i+1:] {
		if n.Visible() && basketRe.MatchString(n.Text) {
			out = append(out, n)
		}
	}
	return out
}
