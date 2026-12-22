package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func page(texts ...string) []Node {
	var ns []Node
	for i, t := range texts {
		ns = append(ns, Node{Text: t, Left: 10, Right: 100, Top: i * 40, Bottom: i*40 + 30})
	}
	return ns
}

func TestParseDay(t *testing.T) {
	head := []string{"Calorie records", "March 5, 2026", "Total burned", "900", "/", "2,000 kcal", "Total consumed"}
	list := []string{"/", "1,800 kcal", "Diet log", "Breakfast", "Lunch",
		"Breakfast", "Recommended: 450–600 kcal", "245 kcal", "Elma", "100 g", "52 kcal", "Tam buğday ekmeği", "80 g", "193 kcal",
		"Extra evening meal", "Recommended: 0–90 kcal", "1,200 kcal", "Kuru yemiş", "200 g", "1,200 kcal", "Select date", "5"}
	d, err := parseDay(page(append(append(head, "1,445"), list...)...))
	if err != nil {
		t.Fatal(err)
	}
	if d.Date != "2026-03-05" || d.Total != 1445 || len(d.Items) != 3 {
		t.Fatalf("got %+v", d)
	}
	if want := (Item{"Extra evening meal", "Kuru yemiş", "200 g", 1200}); d.Items[2] != want {
		t.Fatalf("got %+v", d.Items[2])
	}
	// A page caught while loading must not pass as a real day.
	if _, err := parseDay(page(append(append(head, "2,600"), list...)...)); err == nil {
		t.Fatal("stale total accepted")
	}
	if _, err := parseDay(page(append(head, "2,600", "Diet log", "Breakfast", "Select date")...)); err == nil {
		t.Fatal("total without foods accepted")
	}
}

func TestParseFoodsSkipsCoveredRows(t *testing.T) {
	ns := page("Haşlanmış yumurta", "Frequently recorded", "143 kcal / 100g", "Ayran", "36 kcal / 100ml")
	ns = append(ns, Node{Text: "Done", Left: 10, Right: 100, Top: 160, Bottom: 190})
	f := parseFoods(ns)
	if len(f) != 2 || f[0].Name != "Haşlanmış yumurta" || !f[0].visible || f[1].visible || f[0].Per100 != 143 || f[1].Unit != "ml" {
		t.Fatalf("got %+v", f)
	}
}

func TestServingSheetUnits(t *testing.T) {
	at := func(text string, x, y int) Node {
		return Node{Text: text, Left: x - 15, Right: x + 15, Top: y - 13, Bottom: y + 13}
	}
	cup := []Node{at("Serving size: 240.0 g", 146, 857), at("Weight estimation", 571, 857), at("1", 83, 949), at("cup", 627, 948),
		at("g", 311, 1036), at("cup", 394, 1036), at("1", 96, 1161)}
	if unit, tabs := sheetUnits(cup); unit != "cup" || len(tabs) != 1 || tabs[0].X() != 311 {
		t.Fatalf("got %q %+v", unit, tabs)
	}
	ml := []Node{at("Serving size: 100.0 mL", 154, 857), at("100", 107, 949), at("mL", 630, 948), at("mL", 360, 1036)}
	if unit, _ := sheetUnits(ml); !hasServing(ml) || !isWeight(unit) {
		t.Fatalf("got %q", unit)
	}
}

func TestBasketCount(t *testing.T) {
	at := func(text string, x, y int) Node {
		return Node{Text: text, Left: x - 15, Right: x + 15, Top: y - 13, Bottom: y + 13}
	}
	if n := basketCount([]Node{at("7", 96, 1343), at("1", 63, 1439), at("2", 89, 1412), at("Done", 406, 1439)}); n != 2 {
		t.Fatalf("got %d", n)
	}
	if n := basketCount([]Node{at("2", 89, 1412)}); n != -1 {
		t.Fatalf("got %d without Done", n)
	}
}

func TestBearer(t *testing.T) {
	h := bearer(strings.Repeat("a", 32), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	for auth, want := range map[string]int{"": 401, "Bearer ": 401, "Bearer x": 401, "Bearer " + strings.Repeat("a", 32): 200} {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%q: got %d, want %d", auth, w.Code, want)
		}
	}
}

func TestMenuOptionIgnoresDayList(t *testing.T) {
	at := func(text string, y int) Node {
		return Node{Text: text, Left: 10, Right: 100, Top: y - 15, Bottom: y + 15}
	}
	list := at("Extra morning meal", 1289)
	if _, ok := menuOption([]Node{list}, "Extra morning meal"); ok {
		t.Fatal("matched the day list without a menu")
	}
	n, ok := menuOption([]Node{list, at("Extra morning meal", 632), at("Cancel", 884)}, "Extra morning meal")
	if !ok || n.Y() != 632 {
		t.Fatalf("got %+v %v", n, ok)
	}
}

func TestSameItems(t *testing.T) {
	a, b := Item{"Lunch", "Pilav", "150 g", 522}, Item{"Lunch", "Ayran", "200 ml", 72}
	if !sameItems([]Item{a, b}, []Item{b, a}) {
		t.Error("order must not matter")
	}
	if sameItems([]Item{a, b}, []Item{a, a}) || sameItems([]Item{a}, nil) {
		t.Error("lost food not noticed")
	}
	if !sameItems([]Item{b}, []Item{{"Lunch", "Ayran", "200 mL", 72}}) {
		t.Error("ml and mL must match")
	}
}

func TestBasketRowsIgnoresPageBehind(t *testing.T) {
	ns := page("156 kcal/50 g", "Recorded", "Cancel", "1 item, 4 kcal total", "Haşlanmış yumurta", "4 kcal/3 g", "Done")
	ns[0].Top, ns[0].Bottom = 690, 710 // drawn lower than the basket title, but behind it
	if r := basketRows(ns); len(r) != 1 || r[0].Text != "4 kcal/3 g" {
		t.Fatalf("got %+v", r)
	}
}

func TestNotSent(t *testing.T) {
	for msg, want := range map[string]bool{
		"adb shell: exit status 1: * daemon started successfully\nadb: device '10.0.0.2:5555' not found": true,
		"adb shell: exit status 1: adb: device offline":                                                  true,
		"adb shell: exit status 255: ":                                                                   false, // may have run
		"adb shell: exit status 127: sh: x: not found":                                                   false,
	} {
		if notSent.MatchString(msg) != want {
			t.Errorf("%q: want %v", msg, want)
		}
	}
}

func TestSaveErrorSaysWhetherSaved(t *testing.T) {
	cause := errors.New("unexpected screen")
	if got := saveError(cause).Error(); !strings.HasPrefix(got, "NOT SAVED") {
		t.Errorf("got %q", got)
	}
	if got := saveError(fmt.Errorf("%w: %w", errConfirmed, cause)).Error(); !strings.HasPrefix(got, "PROBABLY SAVED") || !strings.Contains(got, cause.Error()) {
		t.Errorf("got %q", got)
	}
}
