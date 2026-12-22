package main

import (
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
}

func TestBasketRowsIgnoresPageBehind(t *testing.T) {
	ns := page("156 kcal/50 g", "Recorded", "Cancel", "1 item, 4 kcal total", "Haşlanmış yumurta", "4 kcal/3 g", "Done")
	ns[0].Top, ns[0].Bottom = 690, 710 // drawn lower than the basket title, but behind it
	if r := basketRows(ns); len(r) != 1 || r[0].Text != "4 kcal/3 g" {
		t.Fatalf("got %+v", r)
	}
}
