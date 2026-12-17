package catalog

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"mensaplan/internal/food2050"
)

// Every entry of canteens.json is complete and plausible, so a typo in it fails here instead of
// showing a canteen without menus, opening times or the right distance.
func TestCanteens(t *testing.T) {
	// A misspelt field name would be ignored otherwise.
	strict := json.NewDecoder(bytes.NewReader(canteensJSON))
	strict.DisallowUnknownFields()
	if err := strict.Decode(new(Catalog)); err != nil {
		t.Fatalf("canteens.json: %v", err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}

	id := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	address := regexp.MustCompile(`^\S.*, \d{4} \S`)
	hours := regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d$`)
	sources := map[any]string{} // ETH id or FOOD2050 address -> the canteen that has it
	for _, canteen := range c.Canteens {
		fail := func(format string, args ...any) {
			t.Helper()
			t.Errorf(canteen.ID+": "+format, args...)
		}
		source := func(key any) {
			t.Helper()
			if other, ok := sources[key]; ok {
				fail("has the same menu source as %s: %v", other, key)
			}
			sources[key] = canteen.ID
		}

		if !id.MatchString(canteen.ID) {
			fail("the id must be lower-case letters, digits and single hyphens")
		}
		if strings.TrimSpace(canteen.Name) == "" {
			fail("no name")
		}
		if !address.MatchString(canteen.Address) {
			fail(`address %q, want one like "Rämistrasse 101, 8092 Zürich"`, canteen.Address)
		}
		// Northern Switzerland, from Basel to beyond Winterthur; swapped values are outside.
		if canteen.Lat < 47 || canteen.Lat > 48 || canteen.Lng < 7 || canteen.Lng > 9.5 {
			fail("lat %v, lng %v is not around Zürich or Basel", canteen.Lat, canteen.Lng)
		}

		if canteen.ETH != 0 {
			source(canteen.ETH)
			continue // ETH publishes the serving times with the menus
		}
		meals := map[string]bool{}
		for _, page := range canteen.Food2050 {
			source(page.URL)
			if !strings.HasPrefix(page.URL, food2050.Origin+"/") || !strings.Contains(page.URL, "/menu/week/") || strings.ContainsAny(page.URL, "?#") {
				fail("menu address %q, want %s/…/menu/week/… without anything after a ? or #", page.URL, food2050.Origin)
			}
			if page.Meal != "lunch" && page.Meal != "dinner" {
				fail(`meal %q, want "lunch" or "dinner"`, page.Meal)
			}
			if meals[page.Meal] {
				fail("two menu pages for %s", page.Meal)
			}
			meals[page.Meal] = true
		}
		for meal, times := range map[string]string{"lunch": canteen.Lunch, "dinner": canteen.Dinner} {
			switch from, to, _ := strings.Cut(times, "-"); {
			case !meals[meal] && times != "":
				fail("serving times for %s, but no menu page for it", meal)
			case meals[meal] && (!hours.MatchString(times) || from >= to):
				fail(`%s times %q, want them like "11:00-14:00"`, meal, times)
			}
		}
	}
}
