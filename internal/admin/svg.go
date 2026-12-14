package admin

import (
	"fmt"
	"html/template"
	"math"
)

// The time charts are drawn in the browser (admin.js), from /admin/data.json. The few small
// pictures in tables are drawn here, as inline SVG coloured by classes in admin.css: the
// site's content security policy allows no style attributes.

// Meter draws a share (0 to 1) as a short bar on a track, for a table cell.
func Meter(share float64) template.HTML {
	const w, h = 120, 8
	fill := math.Max(0, math.Min(1, share)) * w
	return template.HTML(fmt.Sprintf(`<svg class="meter" viewBox="0 0 %d %d" width="%d" height="%d" aria-hidden="true"><rect class="track" width="%d" height="%d" rx="2"/><rect class="bar s1" width="%.1f" height="%d" rx="2"/></svg>`,
		w, h, w, h, w, h, fill, h))
}
