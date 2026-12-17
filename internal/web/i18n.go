package web

import (
	"fmt"
	"html"
	"html/template"
	"time"
)

// texts holds every interface text in English and German. Menu texts come from the
// sources and are not translated here. The page carries all of them, for app.js.
var texts = map[string]map[string]string{
	"en": {
		"search":          "Search dishes",
		"brand":           "Mensaplan Zürich",
		"pageTitle":       "Mensaplan Zürich",
		"pageDescription": "Today's menus of 34 canteens at ETH, UZH and around Zurich on one page, with prices, photos and allergens. Filter for vegetarian and vegan, star your favourites.",
		"settings":        "Settings",
		"close":           "Close",
		"day":             "Day",
		"meal":            "Meal",
		"dayMeal":         "Day, meal",
		"backToday":       "Back to today",
		"lunch":           "Lunch",
		"dinner":          "Dinner",
		"vegan":           "Vegan",
		"vegetarian":      "Vegetarian",
		"open":            "Open",
		"closed":          "Closed",
		"favourite":       "Favourite",
		"star":            "Star dish",
		"starred":         "Starred",
		"allergens":       "Allergens",
		"noAllergens":     "None declared",
		"nutrition":       "Nutrition",
		"noNutrition":     "No nutrition values published",
		"allValues":       "All values",
		"hideValues":      "Hide values",
		"carbs":           "Carbs",
		"per100g":         "per 100 g",
		"portion":         "portion",
		"energy":          "Energy",
		"fat":             "Fat",
		"saturates":       "of which saturates",
		"carbohydrates":   "Carbohydrates",
		"sugars":          "of which sugars",
		"fibre":           "Fibre",
		"protein":         "Protein",
		"salt":            "Salt",
		"student":         "Student",
		"staff":           "Staff",
		"external":        "External",
		"map":             "Map",
		"noResults":       "Nothing matches your filters.",
		"hiddenDishes":    "%d dishes hidden by your allergen settings.",
		"starredToday":    "★ %d starred dishes on this day's menus.",
		"noMenusToday":    "No menus for %s. Showing %s.",
		"unreadableDay":   "The day in this link couldn't be read. Showing %s.",
		"nothingYet":      "No menus are available yet. They usually appear on Friday for the next week.",
		"offline":         "Offline (menus saved at %d)",
		"setPrices":       "Displayed price",
		"setBudget":       "Budget per dish",
		"noLimit":         "No limit",
		"setOverBelow":    "Show off-budget dishes below",
		"overBudget":      "Over budget",
		"setCampuses":     "My campuses",
		"setDiet":         "Diet",
		"dietAll":         "All",
		"setOpenNow":      "Only canteens open now",
		"setNear":         "Sort canteens by distance",
		"nearFailed":      "Your location is not available, so sorting by distance was turned off.",
		"setAllergens":    "Filter out",
		"setStarred":      "Starred dishes",
		"setNoStarred":    "No starred dishes yet.",
		"none":            "None",
		"back":            "Back",
		"setLanguage":     "Language",
		"setTheme":        "Theme",
		"setSearch":       "Search bar",
		"setOpenAll":      "Expanded dishes",
		"setNoFooter":     "Remove footer",
		"setStats":        "Anonymous statistics",
		"groupSorting":    "Sorting preferences",
		"groupApp":        "App",
		"groupFeedback":   "Feedback",
		"feedbackHelp":    "Found a bug, have a feature request or want to chat? Write to",
		"feedbackReply":   "Every message gets an answer.",
		"feedbackSource":  "Wrong or missing details, like a missing photo or nutrition values per portion? Those come from the canteens, so please report them there: this site shows the menus exactly as the canteens publish them.",
		"themeSystem":     "System",
		"themeLight":      "Light",
		"themeDark":       "Dark",
		"footer":          "Menus from ETH Zurich and FOOD2050 (ZFV).",
		"updated":         "Updated %[1]s.",
		"never":           "not yet",
		"setApp":          "Use as an app",
		"setAppHelp":      "Add Mensaplan to your home screen. It opens full screen, like an app, and works offline.",
		"showHow":         "Show how",
		"install":         "Install",
		"appTitle":        "Add to Home Screen",
		"iosStep1":        "Tap the Share button. In Safari on iOS 26, tap the three-dot button first.",
		"iosStep2":        "Scroll down and tap “Add to Home Screen”.",
		"iosStep3":        "Tap “Add”. If you see “Open as Web App”, leave it on.",
		"androidStep1":    "Open the browser menu.",
		"androidStep2":    "Tap “Install app” or “Add to Home screen”.",
		"androidStep3":    "Confirm with “Install”.",
		"csQuestion":      "Do you study computer science?",
		"setMode":         "informatiker",
		"yes":             "Yes",
		"no":              "No",
	},
	"de": {
		"search":          "Gerichte suchen",
		"brand":           "Mensaplan Zürich",
		"pageTitle":       "Mensaplan Zürich",
		"pageDescription": "Die heutigen Menüs von 34 Mensen der ETH, UZH und in Zürich auf einer Seite, mit Preisen, Fotos und Allergenen. Vegetarisch und vegan filtern, Favoriten markieren.",
		"settings":        "Einstellungen",
		"close":           "Schliessen",
		"day":             "Tag",
		"meal":            "Mahlzeit",
		"dayMeal":         "Tag, Mahlzeit",
		"backToday":       "Zurück zu heute",
		"lunch":           "Mittag",
		"dinner":          "Abend",
		"vegan":           "Vegan",
		"vegetarian":      "Vegetarisch",
		"open":            "Offen",
		"closed":          "Geschlossen",
		"favourite":       "Favorit",
		"star":            "Gericht markieren",
		"starred":         "Markiert",
		"allergens":       "Allergene",
		"noAllergens":     "Keine deklariert",
		"nutrition":       "Nährwerte",
		"noNutrition":     "Keine Nährwerte angegeben",
		"allValues":       "Alle Werte",
		"hideValues":      "Werte ausblenden",
		"carbs":           "Kohlenh.",
		"per100g":         "pro 100 g",
		"portion":         "Portion",
		"energy":          "Energie",
		"fat":             "Fett",
		"saturates":       "davon gesättigte Fettsäuren",
		"carbohydrates":   "Kohlenhydrate",
		"sugars":          "davon Zucker",
		"fibre":           "Ballaststoffe",
		"protein":         "Eiweiss",
		"salt":            "Salz",
		"student":         "Studierende",
		"staff":           "Mitarbeitende",
		"external":        "Externe",
		"map":             "Karte",
		"noResults":       "Nichts passt zu deinen Filtern.",
		"hiddenDishes":    "%d Gerichte wegen deiner Allergen-Einstellungen ausgeblendet.",
		"starredToday":    "★ %d markierte Gerichte auf den Menüs dieses Tages.",
		"noMenusToday":    "Keine Menüs für %s. Angezeigt wird %s.",
		"unreadableDay":   "Der Tag in diesem Link konnte nicht gelesen werden. Angezeigt wird %s.",
		"nothingYet":      "Noch keine Menüs verfügbar. Sie erscheinen meist am Freitag für die nächste Woche.",
		"offline":         "Offline (Menüs gespeichert am %d)",
		"setPrices":       "Angezeigter Preis",
		"setBudget":       "Budget pro Gericht",
		"noLimit":         "Kein Limit",
		"setOverBelow":    "Gerichte über dem Budget unten zeigen",
		"overBudget":      "Über dem Budget",
		"setCampuses":     "Meine Campusse",
		"setDiet":         "Ernährung",
		"dietAll":         "Alle",
		"setOpenNow":      "Nur jetzt geöffnete Mensen",
		"setNear":         "Mensen nach Entfernung sortieren",
		"nearFailed":      "Dein Standort ist nicht verfügbar, darum ist das Sortieren nach Entfernung ausgeschaltet.",
		"setAllergens":    "Herausfiltern",
		"setStarred":      "Markierte Gerichte",
		"setNoStarred":    "Noch keine markierten Gerichte.",
		"none":            "Keine",
		"back":            "Zurück",
		"setLanguage":     "Sprache",
		"setTheme":        "Darstellung",
		"setSearch":       "Suchleiste",
		"setOpenAll":      "Gerichte ausklappen",
		"setNoFooter":     "Fusszeile entfernen",
		"setStats":        "Anonyme Statistik",
		"groupSorting":    "Sortiereinstellungen",
		"groupApp":        "App",
		"groupFeedback":   "Feedback",
		"feedbackHelp":    "Einen Fehler gefunden, einen Wunsch für eine neue Funktion oder Lust zu plaudern? Schreib an",
		"feedbackReply":   "Jede Anfrage wird beantwortet.",
		"feedbackSource":  "Falsche oder fehlende Angaben, etwa ein fehlendes Foto oder Nährwerte pro Portion? Diese stammen von den Mensen, bitte melde sie dort: Diese Seite zeigt die Menüs genau so, wie die Mensen sie veröffentlichen.",
		"themeSystem":     "System",
		"themeLight":      "Hell",
		"themeDark":       "Dunkel",
		"footer":          "Menüs von der ETH Zürich und FOOD2050 (ZFV).",
		"updated":         "Aktualisiert %[1]s.",
		"never":           "noch nie",
		"setApp":          "Als App nutzen",
		"setAppHelp":      "Füge Mensaplan zu deinem Home-Bildschirm hinzu. Es öffnet sich im Vollbild wie eine App und funktioniert auch offline.",
		"showHow":         "So geht’s",
		"install":         "Installieren",
		"appTitle":        "Zum Home-Bildschirm",
		"iosStep1":        "Tippe auf «Teilen». In Safari ab iOS 26 zuerst auf die Taste mit den drei Punkten.",
		"iosStep2":        "Scrolle nach unten und tippe auf «Zum Home-Bildschirm».",
		"iosStep3":        "Tippe auf «Hinzufügen». Lass «Als Web-App öffnen» eingeschaltet, falls es angezeigt wird.",
		"androidStep1":    "Öffne das Browsermenü.",
		"androidStep2":    "Tippe auf «App installieren» oder «Zum Startbildschirm hinzufügen».",
		"androidStep3":    "Bestätige mit «Installieren».",
		"csQuestion":      "Studierst Du Informatik?",
		"setMode":         "informatiker",
		"yes":             "Ja",
		"no":              "Nein",
	},
}

// translate returns the text for key in lang, formatted with args like fmt.Sprintf.
// Modes are hidden variants of the page, which the visitor's browser switches on (see setMode in
// app.js, and boot.js): "informatiker" is the only one. A mode changes some texts (modeTexts)
// and shows the dish photos as ASCII art (see photos.ASCIISuffix). Like the language, it is
// never sent to the server: every page carries the texts of every mode, and app.css shows those
// of the mode in <html data-mode>.
var modes = []string{"informatiker"}

// modeTexts are the texts that differ in a mode, by mode, language and key. A text without an
// entry here is the same in every mode; so is one in a language without an entry for it.
//
// Beyond these, the Informatiker mode writes ae, oe and ue for the umlauts everywhere on the
// page, and _ for the spaces in dish names, shows its switches as true and false, and its
// photos as ASCII art (see app.js and app.css).
var modeTexts = map[string]map[string]map[string]string{
	"informatiker": {
		"en": {
			"brand":        "MENSAPLAN_ZUERICH",
			"updated":      "Update: %[2]s", // the time of the last refresh in Unix time
			"setStarred":   "Starred nodes",
			"setSearch":    "Binary search tree",
			"open":         "200 OK",
			"closed":       "503 Service Unavailable",
			"noResults":    "404 Not Found",
			"groupSorting": "Comparator",
			"setLanguage":  "Σ*",
			"setTheme":     "Theme",
			"setApp":       "npm install mensaplan",
			"backToday":    "cd ~",
			"setNear":      "Use Dijkstra",
		},
		"de": {
			"brand":        "MENSAPLAN_ZUERICH",
			"updated":      "Update: %[2]s",
			"setStarred":   "Markierte Knoten",
			"setSearch":    "Binärer Suchbaum",
			"open":         "200 OK",
			"closed":       "503 Service Unavailable",
			"noResults":    "404 Not Found",
			"groupSorting": "Comparator",
			"setLanguage":  "Σ*",
			"setTheme":     "Theme",
			"setApp":       "npm install mensaplan",
			"backToday":    "cd ~",
			"setNear":      "Dijkstra verwenden",
		},
	},
}

// modeMarkup are texts of a mode in HTML, for those that need more than text, like a formula.
// They are written into the page as they are, and only there: app.js doesn't get them.
var modeMarkup = map[string]map[string]map[string]template.HTML{
	"informatiker": {
		"en": {"setBudget": formula("shownDishes")},
		"de": {"setBudget": formula("angezeigteGerichte")},
	},
}

// formula is the budget's heading in the Informatiker mode, written as the mathematical
// formula for it: max_{g ∈ dishes} c(g), the highest price c of the dishes shown.
func formula(dishes string) template.HTML {
	return template.HTML(`<span class="formula"><span class="op">max</span><sub><var>g</var> ∈ ` + dishes +
		`</sub> <var>c</var>(<var>g</var>)</span>`)
}

// hasModeText reports whether any language has a text of key of its own in mode.
func hasModeText(mode, key string) bool {
	for _, lang := range []string{"en", "de"} {
		if _, ok := modeTexts[mode][lang][key]; ok {
			return true
		}
		if _, ok := modeMarkup[mode][lang][key]; ok {
			return true
		}
	}
	return false
}

// modeHTML is a text of key in a language and mode as HTML: the mode's markup, else its text
// (see translateIn), escaped.
func modeHTML(mode, lang, key string, args ...any) template.HTML {
	if markup, ok := modeMarkup[mode][lang][key]; ok {
		return markup
	}
	return template.HTML(html.EscapeString(translateIn(mode, lang, key, args...)))
}

// translateIn is translate in a mode: the mode's own text, where it has one.
func translateIn(mode, lang, key string, args ...any) string {
	s, ok := modeTexts[mode][lang][key]
	if !ok {
		return translate(lang, key, args...)
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

func translate(lang, key string, args ...any) string {
	s, ok := texts[lang][key]
	if !ok {
		s = texts["en"][key]
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

var allergenNames = map[string]map[string]string{
	"en": {"gluten": "Gluten", "crustaceans": "Crustaceans", "eggs": "Eggs", "fish": "Fish", "peanuts": "Peanuts",
		"soy": "Soy", "milk": "Milk", "nuts": "Nuts", "celery": "Celery", "mustard": "Mustard", "sesame": "Sesame",
		"sulphites": "Sulphites", "lupin": "Lupin", "molluscs": "Molluscs"},
	"de": {"gluten": "Gluten", "crustaceans": "Krebstiere", "eggs": "Eier", "fish": "Fisch", "peanuts": "Erdnüsse",
		"soy": "Soja", "milk": "Milch", "nuts": "Nüsse", "celery": "Sellerie", "mustard": "Senf", "sesame": "Sesam",
		"sulphites": "Sulfite", "lupin": "Lupinen", "molluscs": "Weichtiere"},
}

var dietNames = map[string]map[string]string{
	"en": {"vegan": "vegan", "vegetarian": "vegetarian", "meat": "meat", "fish": "fish"},
	"de": {"vegan": "vegan", "vegetarian": "vegetarisch", "meat": "Fleisch", "fish": "Fisch"},
}

var (
	weekdaysShort = map[string][]string{
		"en": {"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
		"de": {"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"},
	}
	weekdaysLong = map[string][]string{
		"en": {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		"de": {"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"},
	}
	weekdaysInitial = map[string][]string{ // Monday first, as in the day picker
		"en": {"M", "T", "W", "T", "F", "S", "S"},
		"de": {"M", "D", "M", "D", "F", "S", "S"},
	}
	months = map[string][]string{
		"en": {"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"},
		"de": {"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November", "Dezember"},
	}
)

// shortDay formats a date for the day strip: "Mon 26" / "Mo 26".
func shortDay(lang string, d time.Time) string {
	return fmt.Sprintf("%s %d", weekdaysShort[lang][d.Weekday()], d.Day())
}

// longDay formats a date in a sentence: "Monday 26 October" / "Montag, 26. Oktober".
func longDay(lang string, d time.Time) string {
	if lang == "de" {
		return fmt.Sprintf("%s, %d. %s", weekdaysLong[lang][d.Weekday()], d.Day(), months[lang][d.Month()-1])
	}
	return fmt.Sprintf("%s %d %s", weekdaysLong[lang][d.Weekday()], d.Day(), months[lang][d.Month()-1])
}
