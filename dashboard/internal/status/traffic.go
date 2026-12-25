package status

import (
	"math"
	"strconv"
)

// HistorySeconds is the longest time window shared by collection and charts.
const HistorySeconds = 15 * 60

// Sample covers an observed interval. A nil direction denotes a gap.
type Sample struct {
	Start    float64  `json:"start"`
	End      float64  `json:"end"`
	Download *float64 `json:"download"`
	Upload   *float64 `json:"upload"`
}

// FormatRate uses the same decimal units in the JSON feed and the charts.
func FormatRate(bits float64) string {
	units := [...]string{"bit/s", "kbit/s", "Mbit/s", "Gbit/s", "Tbit/s"}
	i := 0
	for bits >= 1000 && i < len(units)-1 {
		bits /= 1000
		i++
	}
	return strconv.FormatFloat(math.Round(bits*100)/100, 'f', -1, 64) + " " + units[i]
}
