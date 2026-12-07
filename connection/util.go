package connection

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

func HashrateFormat(hs float64) string {
	if hs < 0 || math.IsNaN(hs) || math.IsInf(hs, 0) {
		return "暂无数据"
	}
	units := [...]string{"H/s", "kH/s", "MH/s", "GH/s", "TH/s", "PH/s", "EH/s"}
	i := 0
	for hs >= 1000 && i < len(units)-1 {
		hs /= 1000
		i++
	}
	if hs > 0 && hs < 0.01 {
		return strconv.FormatFloat(hs, 'g', 2, 64) + " " + units[i]
	}
	n := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(hs, 'f', 2, 64), "0"), ".")
	return n + " " + units[i]
}

// An absent algorithm has no sample; zero is a valid reported rate.
type Hashrates map[string]float64

func (h Hashrates) Add(other Hashrates) {
	for algo, hs := range other {
		h[algo] += hs
	}
}

func (h Hashrates) String() string {
	if len(h) == 0 {
		return "暂无数据"
	}
	lines := make([]string, 0, len(h))
	for algo, hs := range h {
		lines = append(lines, algo+" · "+HashrateFormat(hs))
	}
	sort.Strings(lines)
	return strings.Join(lines, "；")
}
